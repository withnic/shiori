# Phase 01: プロジェクト骨格・CLI ルーター・アーキテクチャ検査・共通基盤（前半）

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* 初回実装フェーズ（設計書 `docs/design/01〜04` と `docs/specs/001_initial_mvp.md` が整備済み）。
* まだ `go.mod` および Go ソースコードは存在しない。
* 共通基盤のうち `osfs`・`ignore` は次の Phase 01b で実装する（本フェーズでは作らない）。
* 実行コマンドは `go run ./cmd/shiori`（リポジトリ直下に `main` パッケージは置かない）。

## 3. 今回の実装タスク

### 3.1 プロジェクト骨格・最小ビルド対象
1. リポジトリルートで `go mod init shiori` を実行し、`go` ディレクティブを `1.23` にした**外部依存ゼロ（標準ライブラリのみ）** の `go.mod` を作成する（`toolchain` 行は付けない）。
2. `cmd/shiori/main.go`: `cli.Run(os.Args[1:], cli.Deps{...})` を呼び、戻り値で `os.Exit` するだけにする。`WorkDir` は `os.Getwd()`、`Stdout`/`Stderr` は `os.Stdout`/`os.Stderr`、`Clock`/`Sleeper` は実実装を渡す。
3. `internal/cli/app.go`:
   * `Run(args []string, deps Deps) int` と `Deps{WorkDir string; Stdout, Stderr io.Writer; Clock clock.Clock; Sleeper clock.Sleeper}`。
   * サブコマンドルーター（`init`, `sync`, `find`, `slice`, `grep`, `doctor`）。`--help`/`-h` は使い方を `stdout` に出して `0`、`--version` は `shiori <version>`（パッケージ変数 `Version = "dev"`）を出して `0`、引数なしは使い方を `stderr` に出して `E_INVALID_ARGS`（`1`）、未知のサブコマンドは `E_INVALID_ARGS`。
   * **フラグ解析ヘルパー**: 標準 `flag.FlagSet` で、フラグと位置引数を任意の順序で受け付ける（解析 → 最初の位置引数を取り出す → 残りを再解析、を繰り返す。`--` 以降はすべて位置引数）。未知フラグ・値不正は `E_INVALID_ARGS`。`flag` が自前で `stderr` に出す使い方表示は `deps.Stderr` へ向ける。
   * `*apperr.AppError` を `stderr` の `<CODE>: <message>` と終了コードへ変換する処理を集約する。
   * 未実装サブコマンドは `E_INVALID_ARGS: <name> is not implemented yet`（終了コード `1`）を返すスタブとする（後続フェーズで置き換える）。

### 3.2 依存方向の機械検査（`04_architecture_rules.md` §5、`03_architecture.md` §2 準拠）
* `internal/archtest/arch_test.go` を作成し、`go test ./...` で毎回自動実行されるようにする（リポジトリルートは `go.mod` を親方向に探して求める）。
  * **Core 検査**: `internal/features/<feature>/` 配下の `repository.go`・`*_test.go` を除く全 `.go` ファイルを `go/parser`・`go/ast` で検査し、`os`, `os/exec`, `io/fs`, `path/filepath`, `net`, `net/http`, `database/sql`, `github.com/spf13/cobra`, `shiori/internal/shared/osfs`, `shiori/internal/shared/gitclient`, `shiori/internal/shared/pathutil` の import、および `fmt.Print*`, `os.Stdout`, `os.Stderr` の使用（import 別名を解決して判定）があればテストを失敗させる。
  * **Presentation 検査**: `internal/cli/` 配下の `*_test.go` 以外の全 `.go` ファイルで `database/sql`, `os/exec` の import があれば失敗させる。
  * `internal/features/` が未作成の間は Core 検査を 0 件で通過させる。存在するのに 1 件も読めない場合は失敗させる。
  * 検査ロジック自体の単体テストとして、違反を含む Go ソース文字列（`fmt.Println`、別名 import `o "os"` 等）を検査関数に渡して検出できることを確認する。
  * ※ 検査を緩めることは禁止。以降の全フェーズで通し続ける。

### 3.3 共通基盤（`internal/shared/`・前半）
業務ロジックは置かず、2 つ以上の機能が使う基盤のみを実装する。
1. `internal/shared/apperr`:
   * 終了コード `0`〜`5` およびエラーコード定数（`E_INVALID_ARGS`=1, `E_NOT_FOUND`=2, `E_SLICE_TOO_LARGE`=3, `E_LOCK_TIMEOUT`=4, `E_IO_FAILURE`=5）。
   * `*AppError` 型、`Code`, `ExitCode`, `Unwrap`, フォーマット `<CODE>: <message>`。`errors.As` で取り出せること。
2. `internal/shared/clock`:
   * `Clock`（`Now() time.Time`）と `Sleeper`（`Sleep(d time.Duration)`）インターフェース。
   * 実実装（`RealClock`, `RealSleeper`）。
   * テスト用偽実装: `FakeClock`（`Clock` と `Sleeper` の両方を実装し、`Sleep(d)` で `Now()` を `d` 進める。`Advance(d)` も持つ。ゴルーチン安全）と `NoopSleeper`。
3. `internal/shared/gitclient`（`pathutil` のルート解決が使うため本フェーズで作る）:
   * `context.WithTimeout(..., 2*time.Second)` 付き、シェルを介さず固定引数、環境変数 `GIT_OPTIONAL_LOCKS=0` で `git` を実行するクライアント。
   * メソッド: `ShowToplevel(dir)`、`HooksPath(dir)`（`git rev-parse --git-path hooks` を `dir` 基準の絶対パスへ）、`ConfiguredHooksPath(dir)`（`git config --get core.hooksPath`、未設定は空）、`StagedPaths(dir)`（`git diff --cached --name-only --no-renames -z` を NUL で分割）。
   * Git 未インストールや非 Git ディレクトリでもパニックせず、明示的な非 Git 状態（`ErrNotGitRepo` 等）を返す。
4. `internal/shared/pathutil`:
   * POSIX 相対パス正規化（`\` → `/`、`path.Clean`）。
   * リポジトリルート解決（02 §1 の順: `git rev-parse --show-toplevel` → 親方向に `.shiori/` ディレクトリまたは `.git`〔ディレクトリまたはファイル〕→ cwd。最後に `EvalSymlinks`）。
   * パス境界検証 `ResolveSafePath(repoRoot, userPath)`: 02 §3 のとおり。ルート相対で解決（リポジトリ内の絶対パスは受け付ける）、`filepath.Clean`・`filepath.Rel`・`filepath.EvalSymlinks`（ルート側も実パス）でルート外参照・シンボリックリンク脱出を拒否。Windows では大文字小文字無視で比較し、UNC・別ドライブ・ドライブ相対・`:` を含むパス（代替データストリーム）を拒否。戻り値は実パスと POSIX 相対パス。
   * 保護パス拒否: `.git/`、`.shiori/`、`.env`、`.env.*`（任意階層）を、要求パスと実パスの両方のパス要素について、大文字小文字無視・要素末尾の `.`/空白除去で判定し `E_INVALID_ARGS`。判定関数は `IsProtected(relPosix string) bool` として公開し、Phase 01b 以降の走査除外でも使う。
   * 存在しないパスは境界検証後に `E_NOT_FOUND`。

## 4. テスト要件
* **単体テスト**:
  * `cli`: フラグを位置引数の前後どちらに置いても同じ結果になること、`--` 以降の `-x` が位置引数になること、未知のサブコマンド・未知フラグが終了コード `1`、`--help` / `--version` が終了コード `0`。
  * `apperr`: 全エラーコードと終了コード・文字列整形・`errors.As` の検証。
  * `clock`: `FakeClock.Sleep` で `Now()` が進むこと。
  * `gitclient`: `t.TempDir()` で `git init` したリポジトリと非 Git ディレクトリでの各メソッドの結果、日本語ファイル名とリネームの `StagedPaths`（リネーム元・先の両方が得られる）。`git` が見つからない場合だけ `t.Skip` してよい。Git を使うテストは `t.Setenv("GIT_CONFIG_GLOBAL", <空の一時ファイル>)`・`t.Setenv("GIT_CONFIG_NOSYSTEM", "1")` で利用者の設定から切り離す。
  * `pathutil`: POSIX 正規化、サブディレクトリからのルート解決、`.git` がファイルの場合のルート解決、非 Git フォールバック。
* **セキュリティテスト（`pathutil`）**:
  * `../outside.txt`、リポジトリ外の絶対パス、正規化後の脱出パス（`a/../../x`）、リポジトリ外を指すシンボリックリンク、リポジトリ内の `.env` を指すシンボリックリンク、`.git/config`、`.shiori/index.tsv`、`.env`、`sub/.env.local`、`.ENV`、`.git./config` がすべて `E_INVALID_ARGS`（終了コード `1`）で拒否されること。リポジトリ内のファイルを指す絶対パスは受け付けられること。
  * Windows でのみ: UNC パス、別ドライブ、`C:foo`、`main.go:stream` が拒否されること（`runtime.GOOS` で分岐）。
  * シンボリックリンクは `os.Symlink` が失敗する環境でのみ `t.Skip` してよい。
* **アーキテクチャ検査テスト**: `internal/archtest/arch_test.go` が通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/shared/... ./internal/cli/...`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は `CORE.md` の 3 段階エスカレーション修復（各 Level 最大 3 回・計 9 回上限）に従うこと。テスト改ざん（アサーション緩和・削除・スキップ）は厳禁（上記で明示した環境依存の `t.Skip` のみ可）。9 回で未解決の場合は `BLOCKED_REPORT.md` にまとめて終了する。
* 不要な一時ファイル・ビルド成果物（`shiori.exe` 等）を残さないこと。
* 実時間を待つテスト（`time.Sleep` で数秒待つ等）を書かないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンド（`go build ./...`, `reifu hook verify`）の結果
3. 次フェーズ（Phase 01b: `osfs`・`ignore`）への引き継ぎ事項（`Deps` の形、`IsProtected` の仕様、`gitclient` のメソッド）
