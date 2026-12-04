# Phase 04b: 初期化（`shiori init`）・`.gitignore` 登録・`pre-commit` フック・エージェント規約

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`（特に §4.2 `init`）
* `docs/design/03_architecture.md`（特に §5.5・§5.6）
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 04 で `internal/features/index/` の `Repository`（走査・読込・アトミック保存・ロック）、`SyncService`（`Sync` / `Plan` / `Load`）と `shiori sync` が完成・検証済み。

## 3. 今回の実装タスク

### 3.1 Infra 層（`internal/features/index/repository.go` に追加）
* `.shiori/` ディレクトリの作成。
* `.gitignore` の読込と追記（なければ作成）。登録済み判定・改行補完・CRLF 維持の判断は Core が行い、Infra は「内容を読む」「内容を書く」だけにする。
* フック関連: `gitclient.HooksPath` / `ConfiguredHooksPath` の結果取得、`pre-commit` の読込・書込（新規作成時は権限 `0755`）。
* `AGENTS.md` の存在確認と新規作成（`os.O_CREATE|os.O_EXCL` で作成し、既存ファイルは絶対に上書きしない）。

### 3.2 Core 層（`internal/features/index/service.go` に追加）
* **`InitService.Init(ctx, opts) (InitReport, error)`**（02 §4.2 `init`）:
  * `.shiori/` を作成し、`SyncService` を `--full` 相当で実行してフルインデックスを構築する（再実行時も全再構築）。
  * `.gitignore`: `.shiori` / `.shiori/` / `/.shiori` / `/.shiori/` のいずれかの行があれば変更しない。なければ、末尾が改行でないなら改行を補い、既存の改行コード（CRLF なら CRLF）で `.shiori/` を追記した内容を返す。
  * `pre-commit` フック（Git 時のみ）: `core.hooksPath` 設定ありならスキップ理由を返す。既存フックの 1 行目が `sh` / `bash` / `zsh` のシバンかシバンなしなら、マーカーブロック（`# >>> shiori pre-commit hook >>>` 〜 `# <<< shiori pre-commit hook <<<`、中身 `command -v shiori >/dev/null 2>&1 && shiori sync --staged || true`）を置換または末尾追記した内容を返す。それ以外のシバンならスキップ理由を返す。未存在なら `#!/bin/sh` ＋マーカーブロック（LF）。非 Git ならスキップ。
  * エージェント規約スニペット（02 §4.2 の必須内容）とフック連携ガイド（Claude Code `Stop` / Gemini CLI `AfterAgent`。コマンド例は POSIX `shiori sync >/dev/null 2>&1 || true`、PowerShell `shiori sync *> $null; exit 0` のように**必ず終了コード `0`**）の文字列を生成する。
  * `--with-agent-rules`: `AGENTS.md` が未存在なら規約スニペットで作成、既存なら変更せずレポートに「既存のため未変更」を記録。

### 3.3 Presentation 層（`internal/cli/cmd_init.go`, `app.go`）
* `shiori init [--with-agent-rules]` のフラグ解析（位置引数ありは `E_INVALID_ARGS`）・実行・結果サマリ（インデックス件数・`.gitignore` 更新有無・フック登録結果またはスキップ理由）・規約スニペット・フック連携ガイドの `stdout` 出力。スキップ理由と手動手順は `stderr` に出す。
* `cmd/shiori/main.go` での DI 結線。

## 4. テスト要件
* **単体テスト（インメモリモック）**:
  * `.gitignore`: 未存在・登録済み 4 形式・末尾改行なし・CRLF ファイルの各ケース。
  * フック: 未存在（新規）、`sh` シバンの既存フック（既存内容を保持して追記）、既存マーカーブロックの置換（2 回実行で 1 ブロックのまま）、`python` シバン（変更なし・スキップ理由）、`core.hooksPath` 設定あり（変更なし）、非 Git（スキップ）。
  * フック連携ガイドのコマンド例がすべて `|| true` または `exit 0` で終わること。
* **結合テスト（`t.TempDir()` 上の実ファイルシステム。`cli.Run` を `Deps.WorkDir` 指定で呼ぶ）**:
  * Go / TS / Rust 混在の Git リポジトリで `shiori init` を実行し、`.shiori/index.tsv`・`.shiori/manifest.json`・`.gitignore`・フックディレクトリの `pre-commit` が仕様どおり生成されること（権限 `0755` の確認は Windows 以外のみ）。
  * `shiori init` の 2 回目実行（冪等性：`.gitignore` に重複追記されず、`pre-commit` の既存処理が破壊されず、マーカーブロックが 1 つのまま）。
  * `git worktree add` で作った worktree（`.git` がファイル）での `shiori init` が、`git rev-parse --git-path hooks` の場所にフックを登録すること。
  * `shiori init --with-agent-rules` で既存 `AGENTS.md` が 1 バイトも変わらないこと、未存在なら作成されること。
  * 非 Git ディレクトリで `shiori init` がエラーにならずフック登録をスキップすること。
  * 未初期化ディレクトリで `shiori sync` が `.shiori/` を作らず終了コード `2` を返すこと。
  * Git を使うテストは `GIT_CONFIG_GLOBAL`（空の一時ファイル）・`GIT_CONFIG_NOSYSTEM=1` で利用者の設定から切り離す。`core.hooksPath` のケースはテスト内でリポジトリの設定として与える。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が違反ゼロで通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/features/index/ ./internal/cli/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物を残さないこと。このリポジトリ自身の `.git/hooks` や `.gitignore` を書き換えないこと（テストは必ず `t.TempDir()` 上で行う）。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 05: `find` / `slice` コマンド）への引き継ぎ事項
