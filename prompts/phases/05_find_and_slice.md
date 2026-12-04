# Phase 05: 座標検索・行範囲切り出し（`shiori find` / `shiori slice`）

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`（特に §3・§4.1 末尾・§4.2 `find` / `slice`）
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 04 / 04b で `shiori init` / `shiori sync` および `features/index` の `SyncService`（`Sync` / `Plan` / `Load`）と `Repository` が完成・検証済み。

## 3. 今回の実装タスク

### 3.1 `find` 機能（`internal/features/find/`）
* `model.go`: `FindOptions`（`Query`, `Langs`, `Kinds`, `PathPrefix`, `Limit`, `NoSync`）、`FindResult`（`Entries`, `TotalMatches`, `Truncated`, `Warnings`）。
* `service.go` で `IndexSource` インターフェース（`Sync(ctx) error` / `Load(ctx) ([]index.SymbolEntry, error)`）を定義し、`main.go` で `index` のサービスを結線する（`find` に `repository.go` は置かない）。
* `query.go`:
  * 各エントリの `<rel_path>\t<kind>\t<signature>` を対象に、デフォルトはスペース区切りの全語の部分一致（AND・大文字小文字区別なし）。
  * `re:<pattern>` は `(?i)` 付き Go 正規表現で同じ文字列に照合（`re:` 以降が空、または不正正規表現は `E_INVALID_ARGS`）。
* `service.go`:
  * `FindOptions` バリデーション（トリム後の空クエリ・`Limit` の `1..100` 範囲外・未知の `--lang` / `--kind` 値・`..` で始まる／絶対パスの `--path` は `E_INVALID_ARGS`）。
  * `NoSync` が false の場合、`IndexSource.Sync` で Lazy Sync を実行してから `Load` する。未初期化は `E_NOT_FOUND`。Lazy Sync が `E_LOCK_TIMEOUT` の場合は `Warnings` に `shiori: index is locked by another process; showing possibly stale results` を入れて既存インデックスで続行。`NoSync` でインデックス未存在は `E_NOT_FOUND`、解析不能は `E_IO_FAILURE`。
  * `--lang`（CSV）、`--kind`（CSV）、`--path`（標準 `path` で POSIX 正規化し、パス区切り境界で前方一致）フィルタ適用。
  * インデックスのソート順のまま `Limit` 件で切り詰め、超過時は `Truncated = true` と `TotalMatches` を返す。

### 3.2 `slice` 機能（`internal/features/slice/`）
* `model.go`: `SliceRequest`（`File`, `All`, `StartLine`, `EndLine`, `Context`, `Force`）、`SliceResult`、`LineEntry`。
* `repository.go`: `pathutil.ResolveSafePath` でリポジトリルート基準（カレントディレクトリではない）の境界・シンボリックリンク脱出・保護パス・Windows 固有パスを検証する。存在しなければ `E_NOT_FOUND`、ディレクトリや NUL バイトを含むファイルは `E_INVALID_ARGS`、それ以外は CRLF 正規化済み行配列を返す。
* `service.go`（02 §3 の処理順: パース → クランプ → context 拡張 → 250 行チェック → 300 文字切り詰め）:
  * 行範囲パース（`<start>-<end>` または `all`、`start > end` や非数値は `E_INVALID_ARGS`、`--context` は `0..20` 範囲外で `E_INVALID_ARGS`）。
  * `all` 指定時: `total_lines <= 80` なら `1..total_lines`（0 行は出力なし）。`total_lines > 80` で `--force` なしは `E_SLICE_TOO_LARGE`（終了コード `3`）、`--force` ありは全行。`all` では `--context` を無視。
  * 範囲クランプ: `start < 1` → `1`、`end > total_lines` → `total_lines`。ただし `start > total_lines` は `E_INVALID_ARGS`。
  * `--context N` 適用：`[max(1, start-N), min(total_lines, end+N)]` に拡張した上で、`250` 行超過かつ `--force` なしなら `E_SLICE_TOO_LARGE`。
  * 1 行 `300` 文字（rune 基準）超の行は 300 文字で切り詰め末尾に `... [truncated]` を付与。

### 3.3 Presentation 層（`internal/cli/cmd_find.go`, `cmd_slice.go`, `app.go`）
* `shiori find <query...> [--lang ...] [--kind ...] [--path ...] [--limit 30] [--no-sync]`（フラグは位置引数の前後どちらでも可、複数の位置引数はスペースで連結）:
  * 4 カラム TSV を `stdout` へ出力。`Warnings` は `stderr` へ。
  * ヒット 0 件時: `stdout` 空、終了コード `0`、`stderr` に `shiori: 0 matches for "<query>". Try broader keywords or 'shiori grep <query>'.`。
  * 上限超過時: `stderr` に `... (truncated: showing <limit> of <total> matches. Narrow with --path, --lang, or --kind)`。
* `shiori slice <file> <start>-<end> | all [--context N] [--force]`（位置引数はちょうど 2 個）:
  * `<line_num>: <content>` 形式で `stdout` へ出力。
* `cmd/shiori/main.go` へ DI 結線。

## 4. テスト要件
* **単体テスト（高速・モック使用）**:
  * `find`: スペース区切り AND（語が別フィールドにまたがる場合も一致）、大文字小文字無視、`re:` 正規表現・空の `re:`・不正正規表現エラー、`--lang`/`--kind`/`--path` 複合フィルタ、`--path internal/a` が `internal/abc/` に一致しないこと、未知の `--lang` 値エラー、0 件時、上限超過時の `TotalMatches`、`--no-sync` 時の未初期化 `E_NOT_FOUND`、Lazy Sync のロックタイムアウト時に警告付きで結果を返すこと。
  * `slice`: `start < 1` / `end > total_lines` クランプ、`start > total_lines` エラー、`--context` 展開後の 250 行境界（250 行 OK / 251 行 `E_SLICE_TOO_LARGE` / `--force` 許可）、`all` の 80 行境界（80 行 OK / 81 行 `E_SLICE_TOO_LARGE` / 81 行 `--force` OK）、0 行ファイルの `all`、300 文字（rune）超行の切り詰め（マルチバイト含む）。
* **結合テスト・セキュリティテスト（`t.TempDir()` 使用。`cli.Run` を `Deps.WorkDir` 指定で呼ぶ）**:
  * `init` 後にソースファイルを編集・追加・削除し、手動 `sync` なしで `shiori find` を呼ぶと Lazy Sync により最新行番号が返ること。
  * `find` で得た座標をそのまま `slice` へ渡して正確な関数本体が取得できること。`WorkDir` をサブディレクトリにしても同じ `rel_path` で `slice` できること。
  * `shiori find VerifySession --lang go`（フラグが後ろ）と `shiori find --lang go VerifySession` が同じ結果になること。
  * 上限超過時に `stdout` が TSV 行だけで、ヒントが `stderr` に出ること。
  * 未初期化ディレクトリで `shiori find x` が `.shiori/` を作らず終了コード `2` を返すこと。
  * `shiori slice ../outside.txt 1-5`、リポジトリ外へのシンボリックリンク、`.env`、`.ENV`、`.git/config`、`.shiori/index.tsv` がすべて終了コード `1`（`E_INVALID_ARGS`）で拒否されること（シンボリックリンクは作成できない環境でのみ `t.Skip` 可）。存在しないファイルは終了コード `2`。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が違反ゼロで通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/features/find/ ./internal/features/slice/ ./internal/cli/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物を残さないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 06: `grep` / `doctor`）への引き継ぎ事項
