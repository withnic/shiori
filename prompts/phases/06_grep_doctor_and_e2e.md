# Phase 06: 横断検索・診断（`shiori grep` / `shiori doctor`）

> 30 分のステップ制限に収めるため、全体 E2E・並列競合テスト・仕様チェックリスト突合は次の `07_e2e_and_concurrency.md` に分けた（ファイル名は実行管理のため据え置き）。

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`（特に §3・§4.2 `grep` / `doctor`）
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 01〜05 で共通基盤、`arch_test.go`、3 言語パーサー、`init` / `sync` / `find` / `slice` の全機能が完成・検証済み。`index` は書き込みなしの差分計画 `Plan` を持つ。

## 3. 今回の実装タスク

### 3.1 `grep` 機能（`internal/features/grep/`）
外部バイナリ（`rg` 等）に一切依存しない純粋 Go 実装とする。
* `model.go`: `GrepOptions`（`Pattern`, `Path`, `Limit`, `MaxCols`）、`GrepMatch`（`RelPath`, `LineNum`, `Content`）、`GrepResult`（`Matches`, `Truncated`）。
* `repository.go`:
  * 指定 `path`（省略時はリポジトリルート。カレントディレクトリではなくルート基準）を `pathutil.ResolveSafePath` で境界検証（リポジトリ外・シンボリックリンク脱出・`.git/`・`.shiori/`・`.env` / `.env.*`・Windows 固有パスは `E_INVALID_ARGS`、存在しなければ `E_NOT_FOUND`）。
  * ディレクトリ走査ではシンボリックリンクを辿らず、`pathutil.IsProtected`（`.env` / `.env.*` 等）に当たるファイルを必ず除外し、`internal/shared/ignore` で `.gitignore`（ルートとサブディレクトリ）・標準ノイズ（`*.lock`, `package-lock.json`, `Cargo.lock`, `go.sum`, `*.min.*`, `*.svg`, 除外ディレクトリ）・異常ファイル（0B / >1MB / バイナリ / minified）を除外する。
  * `path` がファイルの場合は `.gitignore`・標準ノイズ除外を適用しない（保護パス・異常ファイル判定は適用）。
  * 決定論順（POSIX パス昇順）にファイル内容を 1 ファイルずつ供給する（全ファイルを一度にメモリへ載せない）。
* `service.go`:
  * バリデーション（トリム後の空パターン、`Limit` `1..200` 範囲外、`MaxCols` `20..1000` 範囲外、空または不正な `re:` 正規表現は `E_INVALID_ARGS`）。
  * デフォルトは大文字小文字区別なしの部分一致、先頭 `re:` は `(?i)` 付き正規表現モード。
  * CRLF 正規化後の各行を評価し、`MaxCols`（rune）超過行は切り詰め末尾に `... [truncated]` 付与。`Limit + 1` 件目が見つかった時点で走査を打ち切り `Truncated = true`（返すのは `Limit` 件）。

### 3.2 `doctor` 機能（`internal/features/doctor/`）
* `model.go`: `DoctorReport`, `CheckItem`（`Name`, `Status`: `ok`/`warn`/`error`/`skip`, `Detail`）。
* `repository.go`: リポジトリルート・Git 環境・`.shiori/` の有無・`index.tsv` と `manifest.json` の存在と構文整合性（`index.Load` 相当の解析と manifest の JSON・`version` 検査）・`.shiori/index.lock` の残留有無・`.gitignore` 登録状況・フックディレクトリ（`git rev-parse --git-path hooks`）の `pre-commit` のマーカー有無・`core.hooksPath` 設定有無を収集する。ディスクへは一切書き込まない。
* 未同期ファイル件数は `doctor` 側で定義したインターフェース経由で `index` の `Plan` を DI して得る（差分判定ロジックを複製しない。インデックス破損時は `Plan` を呼ばない）。
* `service.go`: 02 §4.2 の判定表どおりに `DoctorReport` と終了コード（未初期化 `2`、破損 `5`、それ以外 `0`。警告は `0`）を判定。

### 3.3 Presentation 層（`internal/cli/cmd_grep.go`, `cmd_doctor.go`, `app.go`）
* `shiori grep <pattern> [path] [--limit 50] [--max-cols 200]`（フラグは位置引数の前後どちらでも可。位置引数は 1〜2 個）:
  * `<rel_path>:<line_num>: <line_content>` 形式で `stdout` に出力。上限超過時は `stderr` に `... (truncated: showing <limit> of <limit>+ matches. Narrow with path or stricter pattern)`。0 件時は `stdout` 空・終了コード `0`。
* `shiori doctor`: 各検査項目を `[ok|warn|error|skip] <name>: <detail>` の 1 行ずつで `stdout` に出し、判定した終了コードを返す。
* `cmd/shiori/main.go` へ全 6 サブコマンドの最終 DI 結線。

## 4. テスト要件
* **単体テスト**:
  * `grep`: 部分一致・大文字小文字無視・`re:` 正規表現・`--max-cols` 切り詰め（マルチバイト含む）・`--limit` ちょうど（`Truncated = false`）と `--limit + 1`（`Truncated = true`）・ノイズ/異常ファイル除外・バリデーション境界値。
  * `doctor`: 正常状態・未初期化状態（`2`）・インデックス破損（`5`）・manifest の `version` 不一致（`5`）・ロック残留（`warn`・`0`）・未同期あり（`warn`・`0`）・フック未登録・`core.hooksPath` 設定あり・非 Git 環境（フック `skip`）の各パターン。
* **結合テスト・セキュリティテスト（`t.TempDir()` 使用。`cli.Run` を `Deps.WorkDir` 指定で呼ぶ）**:
  * `grep` で `../`、シンボリックリンク脱出、`.env`、`.git/`、`.shiori/` の指定が終了コード `1` で拒否されること。
  * リポジトリ全体の `grep SECRET` で、`.env`・`sub/.env.local` の中身と、リポジトリ外ファイルを指すシンボリックリンクの中身が出力されないこと（シンボリックリンクは作成できない環境でのみ `t.Skip` 可）。
  * `path` にノイズファイル（`package-lock.json`）を明示すると検索されること。
  * `doctor` 実行の前後で `.shiori/` 配下の内容と mtime が変わらないこと。
  * Git を使うテストは `GIT_CONFIG_GLOBAL`（空の一時ファイル）・`GIT_CONFIG_NOSYSTEM=1` で利用者の設定から切り離す。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が違反ゼロで通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/features/grep/ ./internal/features/doctor/ ./internal/cli/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物（`shiori.exe` 等）を残さないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 07: E2E・並列競合テスト・仕上げ）への引き継ぎ事項
