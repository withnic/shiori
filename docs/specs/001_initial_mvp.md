# 001_initial_mvp — shiori 初回 MVP 受け入れチェックリスト

対象設計書:
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`

実装フェーズ（ファイル名順に実行）:
`01_foundation_and_shared` → `01b_shared_fs_and_ignore` → `02_parser_go_and_lexer` → `03_parser_ts_and_rust`（TS/JS のみ）→ `03b_parser_rust` → `04_index_sync_and_init`（sync のみ）→ `04b_init_and_hooks` → `05_find_and_slice` → `06_grep_doctor_and_e2e`（grep / doctor のみ）→ `07_e2e_and_concurrency`

---

## 1. 基盤・アーキテクチャ・セキュリティ境界
- [x] `go.mod` が `go 1.23` ディレクティブ・外部依存ゼロ（標準ライブラリのみ）で構成され、`go build ./cmd/shiori` が通る
- [x] `internal/archtest/arch_test.go` が `03_architecture.md` §2 のルール（Core 禁止 import〔`osfs`・`gitclient`・`pathutil` 含む〕・標準出力禁止、Presentation 禁止 import）を検査し、全フェーズで通過する
- [x] `internal/cli` がフラグと位置引数を任意の順序で受け付け（`--` 対応）、未知のサブコマンド・フラグを `E_INVALID_ARGS` にし、`--help`（終了コード `0`）・`--version` に対応する
- [x] `internal/cli` の `Run(args, Deps)` が `WorkDir`・`Stdout`・`Stderr`・`Clock`・`Sleeper` の注入を受け、テストが `os.Chdir` や実時間待ちなしで CLI を検証できる
- [x] `internal/shared/apperr` で統一終了コード（`0`〜`5`）と構造化エラーコード（`E_INVALID_ARGS` 〜 `E_IO_FAILURE`）が実装されている
- [x] `internal/shared/clock` の `FakeClock` が `Sleep(d)` で `Now()` を進め、ロック待ちのテストが実時間を待たずに終わる
- [x] `internal/shared/pathutil` でリポジトリルート解決（サブディレクトリ・`.git` ファイル〔worktree〕・非 Git フォールバック）、POSIX 正規化、パストラバーサルおよびシンボリックリンク脱出防御、保護パス（`.git/`, `.shiori/`, `.env`, `.env.*`。大文字小文字無視・末尾 `.` 除去・実パスにも適用）拒否、Windows の UNC・別ドライブ・代替データストリーム拒否が動作する
- [x] `internal/shared/osfs` でアトミック書込（Windows 共有違反リトライ最大 10 回）、CRLF 正規化・総行数（02 §1 の定義）、`.shiori/index.lock`（`O_CREATE|O_EXCL`・待機 3 秒・stale 回収 10 秒・削除前の再確認）が動作する
- [x] `internal/shared/ignore` でルートとサブディレクトリの `.gitignore`・標準ノイズ除外・異常ファイル（0B / >1MB / バイナリ / 先頭 5 行平均 >500 文字 minified）スキップが動作し、否定パターンで保護パス・除外ディレクトリを再包含しない
- [x] `internal/shared/gitclient` が 2 秒タイムアウト・`GIT_OPTIONAL_LOCKS=0` で固定コマンドを実行し、`git` 未インストール・非 Git でもパニックしない

## 2. 言語別パーサー（Go / TypeScript(JS) / Rust）
- [x] Go パーサーが `func`, `method`, `struct`, `interface`, `type`, `const`, `var` の正確な `StartLine`〜`EndLine` と 03 §4.1 のシグネチャ（正規化済み・`...` 込み 160 文字以内）を抽出する（部分構文エラー耐性あり）
- [x] TypeScript / JavaScript パーサーが `function`, `class`, `method`（深度 1）, `interface`, `type`（複数行ユニオン型含む）, `enum`, 関数値の `const`（ジェネリック・戻り値インライン型・式本体含む）を正確に抽出し、コメント・文字列・テンプレートリテラル内 `${}`・正規表現リテラル・JSX テキスト内の `'` を誤認しない
- [x] Rust パーサーが `fn`, `struct`, `enum`, `trait`, `impl`, `impl` 内 `fn`（深度 1）, `type`, `mod`, `macro_rules!` を正確に抽出し、直前の `#[...]` アトリビュートを `StartLine` に含め、ネストコメント・生文字列 `r#"..."#`・生識別子 `r#type`・ライフタイム `'a`・文字リテラル `'{'` を誤認しない

## 3. インデックス同期・初期化（`init` / `sync`）
- [ ] `shiori init [--with-agent-rules]` が `.shiori/index.tsv`・`.shiori/manifest.json` を構築し、`.gitignore` へ `.shiori/` を重複なく追記する
- [ ] `shiori init` が Git リポジトリ時に `git rev-parse --git-path hooks` の `pre-commit` へ冪等マーカー付き・非破壊・非ブロッキングで `shiori sync --staged` を登録する（非 Git・`core.hooksPath` 設定時・`sh` 系以外の既存フックでは書き込まずに案内する）
- [ ] `shiori init --with-agent-rules` が既存 `AGENTS.md` を変更せず、未存在時のみ作成する。フック連携ガイドのコマンド例が常に終了コード `0` で終わる
- [ ] `shiori sync [--full | --staged]` が 2 段階変更判定（mtime+size → SHA-256 先頭 16 文字、racy 判定あり）と Double-Checked Locking（ロック後の再読込と再判定）・アトミック保存（`index.tsv` → `manifest.json` の順）を行い、変更 0 件時はロック取得もディスク書き込みも行わない
- [ ] `shiori sync --staged` がリネーム元の削除と非 ASCII パスを取りこぼさない（`--no-renames -z`）
- [ ] 未初期化での `sync` / `find` が `.shiori/` を作らずに `E_NOT_FOUND` を返し、インデックス破損時は `sync` が全再構築する

## 4. 検索・切り出し・診断コマンド（`find` / `slice` / `grep` / `doctor`）
- [ ] `shiori find <query> [--lang] [--kind] [--path] [--limit] [--no-sync]` が Lazy Sync 実行後に 4 カラム TSV を返し、0 件時ヒント（終了コード `0`）・上限超過時ヒント（いずれも標準エラー）・`re:` 正規表現モード・`--lang`/`--kind` の不正値拒否・`--path` のパス境界前方一致に対応する
- [ ] `find` の Lazy Sync がロック待ちタイムアウトした場合、警告を出して既存インデックスで検索を続ける
- [ ] `shiori slice <file> <start>-<end> | all [--context N] [--force]` が境界クランプ・`<= 80L` の `all` 許可・`250` 行上限ガード（`E_SLICE_TOO_LARGE` / 終了コード `3`）・1 行 `300` 文字切り詰めに対応し、パスをリポジトリルート基準で解決する
- [ ] `shiori grep <pattern> [path] [--limit 50] [--max-cols 200]` が `.gitignore`・ノイズ・異常ファイル・`.env` / `.env.*` を除外し、シンボリックリンクを辿らず、件数・行長キャップ付きで検索結果を返す
- [ ] `shiori doctor` がリポジトリルート・Git・フック・`.shiori/` 整合性・ロック残留・未同期件数を診断し、02 §4.2 の判定表どおりの終了コードを返す（ディスクへ書き込まない）

## 5. 品質・テスト・検証
- [ ] 全サブコマンドの結合テスト（Go/TS/Rust 混在リポジトリ、サブディレクトリ実行、非 Git 環境、CRLF ファイル）が通過する
- [ ] セキュリティテスト（パストラバーサル、シンボリックリンク脱出、`.env`/`.git/`/`.shiori/` 拒否、`grep` 走査での `.env` 非出力）が通過する
- [ ] 並列実行テスト（10 ゴルーチン同時 `find` / `sync`）が通常の `go test` でインデックス破損ゼロで通過し、CGO と C コンパイラがある環境では `go test -race` でも通過する（実行できない環境ではその旨を報告する）
- [ ] `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...`）がすべて通過する
