# Phase 07: 全体 E2E・並列競合テスト・仕様チェックリスト突合（仕上げ）

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`（特に §6）
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 01〜06 で全 6 サブコマンド（`init` / `sync` / `find` / `slice` / `grep` / `doctor`）と各機能の単体・結合テストが完成・検証済み。
* CLI は `cli.Run(args, Deps)` で、`Deps.WorkDir`・`Deps.Clock`・`Deps.Sleeper` を差し替えてプロセス内で検証できる。

## 3. 今回の実装タスク
本フェーズはテストの追加と、テストで見つかった不具合の修正が中心。新しい機能は追加しない。

### 3.1 全体 E2E 結合テスト（`internal/cli/e2e_test.go` 等、`t.TempDir()` 上の Go / TS / Rust 混在 Git リポジトリ）
* `init` → `doctor` → `find` → `slice` → ファイル編集/追加/削除 → `find`（Lazy Sync）→ `grep` → `sync --full` の一連フロー。
* サブディレクトリ（例: `packages/api`）を `Deps.WorkDir` とした `find` / `slice` / `grep` / `doctor` 実行で、すべてリポジトリルート基準の POSIX 相対パスが返り、`find` の出力パスをそのまま `slice` に渡せること。
* CRLF 改行ファイル混在時の行番号一致（`find` の座標と `slice` の出力行番号が一致）。
* 全終了コードの網羅確認:
  * `0`: 正常、`find` 0 件。
  * `1`: 不正フラグ・パストラバーサル。
  * `2`: 未初期化での `find` / `sync` / `doctor`、存在しないファイルの `slice`。
  * `3`: `slice` の 251 行指定。
  * `4`: 新しい（stale でない）`.shiori/index.lock` を置いた状態で `shiori sync` を、`Clock` と `Sleeper` に同じ `FakeClock` を渡して実行する（実時間を待たない）。同じ状態で `find` は警告付きで終了コード `0` になること。
  * `5`: `index.tsv` を壊した状態での `doctor`、`find --no-sync`。
* Git を使うテストは `GIT_CONFIG_GLOBAL`（空の一時ファイル）・`GIT_CONFIG_NOSYSTEM=1` で利用者の設定から切り離す。

### 3.2 並列競合テスト
* 10 ゴルーチンが同時に `find`（Lazy Sync 発動）と `sync` を実行するテストを書く。各ゴルーチンの前にファイルを編集しておき、全ゴルーチン終了後に (a) すべての呼び出しが終了コード `0` または（`sync` のみ）`4`、(b) `index.tsv` と `manifest.json` が解析可能、(c) 最終的な `sync` 後のインデックスが全ファイルの最新シンボルを含み重複がない、(d) `.shiori/` に一時ファイルとロックが残っていない、を確認する。ロック待ちは実時計で行ってよいが、1 テストが数秒以内に終わる規模（小さなリポジトリ）にする。
* このテストは通常の `go test` で毎回回る（`-race` なしでも破損ゼロを検証する）。

### 3.3 `-race` による仕上げ確認（`CORE.md` §4: 並行処理の仕上げ確認でだけ実行）
* `go env CGO_ENABLED` が `1` で C コンパイラ（`gcc` / `clang`）が使える環境なら、`go test -race ./internal/...` を 1 回実行して通過させる。
* 実行できない環境（Windows で C コンパイラがない等）では実行せず、完了報告に「`-race` 未実行」と理由を書く。これを理由に `BLOCKED_REPORT.md` を出さない。

### 3.4 仕様チェックリスト確認
* `docs/specs/001_initial_mvp.md` の全項目を実装結果と突合し、満たした項目を `- [x]` にする。満たせない項目は `- [ ]` のまま理由を報告する（`-race` 未実行の場合はその項目を `- [ ]` のままにして理由を書く）。

## 4. 完了条件
* 開発中は追加したテストのパッケージだけを `-v` なしで回す（例: `go test ./internal/cli/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。`-race` は §3.3 のとおり実行可能な環境で 1 回だけ。
* `internal/archtest/arch_test.go` が違反ゼロで通過すること。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物（`shiori.exe` 等）を残さないこと。

## 5. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンド（`go build`, `reifu hook verify`, `go test -race`〔実行可否と理由〕）の結果
3. `docs/specs/001_initial_mvp.md` 受け入れ基準の達成状況サマリ
