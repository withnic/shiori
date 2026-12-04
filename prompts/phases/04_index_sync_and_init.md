# Phase 04: インデックス同期（`shiori sync`）

> 30 分のステップ制限に収めるため、`shiori init`（`.gitignore`・`pre-commit` フック・エージェント規約）は次の `04b_init_and_hooks.md` に分けた（ファイル名は実行管理のため据え置き）。本フェーズでは `sync` と、その前提となる Infra／Core を作る。

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`（特に §2・§4.1・§4.2 `sync`）
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 01〜03b で共通基盤（`internal/shared/*`）、`arch_test.go`、および Go / TypeScript(JS) / Rust の 3 言語パーサー（`internal/features/index/`）が完成済み。

## 3. 今回の実装タスク

### 3.1 Infra 層（`internal/features/index/repository.go`）
業務判断を持たず、単純な I/O に徹する。
* 対象ファイル走査: リポジトリルート配下を `filepath.WalkDir` で走査し、シンボリックリンク（ファイル・ディレクトリとも）は辿らずスキップ。`internal/shared/ignore` によるデフォルト除外ディレクトリ・`.gitignore`（ルートとサブディレクトリ）・標準ノイズ除外、対象拡張子の絞り込みを行い、POSIX 相対パスと `stat` 情報（mtime・size）を返す。パスにタブ・CR・LF を含むファイルは返さない。
* ファイル内容の読込（ハッシュ・パース・異常ファイル判定用）。
* `--staged` 用: `gitclient.StagedPaths` の結果（`--no-renames -z`）を返す。非 Git 時はその旨を返す（フォールバック判断は Core）。
* `.shiori/` の存在確認、`.shiori/index.tsv`・`.shiori/manifest.json` の読込（`os.ReadFile` で一括）と保存（`osfs.WriteFileAtomic`、`index.tsv` → `manifest.json` の順）。
* `.shiori/index.lock` の取得・解放（`internal/shared/osfs` 経由、`Clock`/`Sleeper` は DI）。

### 3.2 Core 層（`internal/features/index/service.go`）
* `Repository` インターフェースを定義し、I/O を抽象化する（`arch_test.go` 遵守）。
* **`SyncService.Sync(ctx, opts) (SyncReport, error)`**（02 §4.1 の Step 0〜8）:
  * Step 0: 未初期化（`.shiori/` なし）は `E_NOT_FOUND`。`index.tsv` / `manifest.json` の欠落・解析不能・`version` 不一致は全再構築に切り替え、警告を `SyncReport.Warnings` に入れる（Core は出力しない）。
  * Step 1〜6: 2 段階変更判定（A: `mtime+size` 一致かつ racy でない → スキップ／B: `size` 一致＋SHA-256 先頭 16 hex 一致 → mtime のみ更新／C: 再パース／D: 削除）。racy 判定は「記録 mtime が `updated_at - 2秒` 以降」。
  * 変更・削除・mtime 更新が **0 件の場合はロック取得もディスク書き込みも一切行わない**。
  * 1 件以上ある場合のみロック取得 → `manifest.json` と `index.tsv` を再読込 → 判定をやり直す（Double-Checked Locking）→ 0 件なら書き込まない → インメモリマージ → `SortSymbols` → アトミック保存（`index.tsv` → `manifest.json`）→ ロック解放（エラー時も解放）。`updated_at` は `Clock` から得る。
  * `--staged` 時は列挙・削除判定をステージ済みパスに限定。非 Git なら通常差分同期にフォールバックし `Warnings` に注意を入れる。
* **`Plan(ctx) (SyncPlan, error)`**: ロックも書き込みもせずに Step 1〜6 の判定結果（追加・更新・削除・mtime 更新の件数）を返す（Phase 06 の `doctor` が未同期件数に使う）。
* **`Load(ctx) ([]SymbolEntry, error)`**: `index.tsv` を読み込んで返す（未存在は `E_NOT_FOUND`、解析不能は `E_IO_FAILURE`）。Phase 05 の `find` が DI で使う。

### 3.3 Presentation 層（`internal/cli/cmd_sync.go`, `app.go`）
* `shiori sync [--full | --staged]` のフラグ解析（`--full` と `--staged` の同時指定・位置引数ありは `E_INVALID_ARGS`）・実行・`Warnings` の `stderr` 出力・1 行サマリ `shiori: synced added=<n> updated=<n> removed=<n> files=<n> symbols=<n>` の `stdout` 出力。
* `cmd/shiori/main.go` での DI 結線（`Deps.Clock` / `Deps.Sleeper` を Repository のロックに渡す）。

## 4. テスト要件
* **単体テスト（`service_test.go`：インメモリモック＋`FakeClock`・実時間待ちなし）**:
  * 初回フルビルド、未変更時はロック取得・書き込みゼロ、mtime 変更＋内容同一時（ハッシュ一致・再パースなし・mtime のみ更新）、内容変更時再パース、ファイル削除時シンボル除去、ファイルが除外対象になったときの除去。
  * racy 判定: 記録 mtime が `updated_at - 2秒` 以降で mtime・size が同じでも内容が変わっていれば再パースすること。
  * Double-Checked Locking（ロック取得後の再読込で別プロセスが同期済みだった場合に書き込みをスキップ、別プロセスが別ファイルを更新済みの場合にその更新を失わずにマージ）。
  * 書き込み順が `index.tsv` → `manifest.json` であること、保存失敗時もロックが解放されること。
  * `--full` 強制再パース、`--staged` 対象限定（リネーム元の削除を含む）、非 Git での `--staged` フォールバック。
  * 未初期化で `E_NOT_FOUND`、破損インデックスで全再構築。
  * `Plan` が書き込み・ロックを行わないこと。
* **結合テスト（`t.TempDir()` 上の実ファイルシステム。`cli.Run` を `Deps.WorkDir` 指定で呼ぶ）**:
  * `.shiori/` を作成済みの Go / TS / Rust 混在ディレクトリで `shiori sync` を実行し、`index.tsv`・`manifest.json` が仕様どおり生成されること。
  * 変更 0 件の `shiori sync` で `index.tsv` と `manifest.json` の内容と mtime が変わらない（ディスク書込ゼロ）こと。
  * シンボリックリンク（作成可能な環境のみ）と `node_modules/`・`.gitignore` 対象・バイナリ・minified がインデックスされないこと。
  * 非 Git ディレクトリでの `shiori sync --staged` がフォールバックし、`stderr` に注意が出ること。
  * Git を使うテストは `GIT_CONFIG_GLOBAL`（空の一時ファイル）・`GIT_CONFIG_NOSYSTEM=1` で利用者の設定から切り離す。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が違反ゼロで通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/features/index/ ./internal/cli/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物を残さないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 04b: `shiori init`）への引き継ぎ事項（`SyncService` / `Plan` / `Load` の I/F）
