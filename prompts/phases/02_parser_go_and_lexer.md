# Phase 02: インデックスモデル・共通レキサー・Go パーサー

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 01 / 01b で `go.mod`、`cmd/shiori/main.go`、`internal/cli/app.go`、`internal/archtest/arch_test.go`、`internal/shared/*`（`apperr`, `clock`, `gitclient`, `pathutil`, `osfs`, `ignore`）が実装・検証済み。
* `internal/features/index/` 配下の Core ファイル（`repository.go` 以外）は `arch_test.go` により厳格に I/O・標準出力が禁止されている。

## 3. 今回の実装タスク

### 3.1 ドメインモデルと正規化（`internal/features/index/model.go`）
* `Language`（`go`, `ts`, `js`, `rs`）、`SymbolEntry`、`FileFingerprint`、`Manifest`、`SyncOptions`、`SyncReport`、`InitOptions`、`InitReport` を `docs/design/02_data_modeling.md` §2.4 に従って定義する。
* シグネチャ正規化関数 `NormalizeSignature(raw string) string`:
  * 改行・CR・タブ・連続空白を単一スペースに圧縮し、前後をトリムする。
  * 正規化後に 160 rune を超える場合は先頭 `157` rune ＋ `...`（`...` 込みで 160 rune 以内。02 §2.1）。
* 決定論ソート関数 `SortSymbols(entries []SymbolEntry)`:
  * `RelPath` → `StartLine` → `EndLine` → `Kind` → `Signature` の昇順。
* TSV 1 行フォーマット関数 `FormatSymbolLine(e SymbolEntry) string` およびパース関数 `ParseSymbolLine(line string) (SymbolEntry, error)`:
  * `<rel_path>:<start_line>-<end_line> (<total_lines>L)\t<lang>\t<kind>\t<signature>`
  * パースは 02 §2.1 のとおり右端から確定する（`rel_path` に `:` や ` (` を含んでも往復できる）。フィールド数不一致・数値不正・`1 <= start <= end <= total` 違反・未知の `lang` はエラー。

### 3.2 パーサーインターフェース・レジストリ（`internal/features/index/parser.go`）
* `LanguageParser` インターフェース：`Parse(relPath string, src []byte) ([]SymbolEntry, int)`（純粋 `[]byte` 入力のみ・ファイル I/O 禁止）。
* `ParserRegistry`: 拡張子（`.go`, `.ts`, `.tsx`, `.js`, `.jsx`, `.mts`, `.cts`, `.rs`）から言語識別子とパーサーを引くレジストリ（Phase 02 時点では Go パーサーを登録し、TS/JS・Rust は Phase 03 で登録できるよう拡張可能にする）。
* 入力 `[]byte` の `\r\n` → `\n` 正規化と総行数計算ヘルパー（02 §1「総行数」の定義。Core なので `osfs` は import せず、同じ定義を純粋関数で持つ）。

### 3.3 共通字句解析ユーティリティ（`internal/features/index/lexer.go`）
Phase 03 の TypeScript/JavaScript・Rust パーサー双方が使う決定論的字句走査基盤を純粋 Go で実装する。
* バイトオフセットと 1-indexed 行番号の正確な追跡（`\n` カウント）。
* 共通スキップ機能：
  * 単一行コメント `// ...`
  * 通常ブロックコメント `/* ... */` およびネスト可能ブロックコメント `/* ... /* ... */ ... */`（オプション切替）
  * 文字列リテラル `"..."` / `'...'`（バックスラッシュエスケープ考慮）
  * テンプレートリテラル `` `...` ``（ネストされた `${ ... }` のブレース深度追跡）
  * Rust 生文字列 `r#"..."#` / `br#"..."#`（`#` の個数一致までスキップ。`r#ident` は生識別子として扱う）
  * 開始ブレース `{` から対応する閉じブレース `}` までの行番号追跡（コメント・文字列内の `{}` を完全に無視）。
  * 閉じられていないコメント・文字列・ブレースはファイル末尾で打ち切り、パニックしない。
* 言語固有の判定（正規表現リテラル・JSX・文字リテラルとライフタイムの区別）は Phase 03 / 03b の各パーサーで実装する。本フェーズでは各パーサーが拡張できる形（スキップ処理をオプションで切り替えられる走査器）にしておく。

### 3.4 Go パーサー（`internal/features/index/parser_go.go`）
* 標準 `go/token` + `go/parser` + `go/ast` を使用し、`parser.ParseFile(fset, relPath, normalizedSrc, 0)` でメモリ内解析する（ディスク I/O なし）。
* 編集中で一部構文エラーを含むファイルでも返却された部分 AST からシンボルを救出する。
* 抽出対象：
  * `*ast.FuncDecl`: レシーバなし → `func`、レシーバあり → `method`。
  * シグネチャは `docs/design/03_architecture.md` §4.1 の規則（`func` は本体 `{` の直前まで、`struct`/`interface` は `type <Name>[型パラメータ] struct|interface`、グループ宣言内でも `type`/`const`/`var` を前置）に従う。
  * `*ast.GenDecl`（`token.TYPE`, `token.CONST`, `token.VAR`）:
    * `TypeSpec`: `*ast.StructType` → `struct`、`*ast.InterfaceType` → `interface`、その他 → `type`。個別の `Spec.Pos()`〜`Spec.End()`。
    * `ValueSpec`: トップレベルの `const` / `var` 宣言（グループ化されたブロック内でも個別の `ValueSpec` 単位で正確な行範囲を抽出）。

## 4. テスト要件
* **単体テスト（純粋メモリ内・高速）**:
  * `model_test.go`: TSV フォーマット＆パースの往復（round-trip）テスト（`rel_path` に `:` と ` (` を含むケース含む）、不正 TSV 行のエラー検出、シグネチャ正規化（タブ・複数行・160 rune ちょうどは切らない／161 rune は 157＋`...`・マルチバイト文字）、決定論ソート。
  * `lexer_test.go`: コメント内ブレース、エスケープ文字列内ブレース、ネストしたブロックコメント、テンプレートリテラル内 `${ { a: 1 } }`、Rust 生文字列 `r##" } "##` の行番号・ブレース対応テスト。
  * `parser_go_test.go`:
    * `func`, `method`（ポインタ/値レシーバ・ジェネリクス）, `struct`, `interface`, `type` エイリアス, `const`（単一・ブロック）, `var`（単一・ブロック）の `StartLine`〜`EndLine` とシグネチャ完全一致。
    * CRLF 改行入力でも行番号が LF と完全一致すること。
    * 構文エラーを含む途中編集ファイルからの部分救出。
    * 空ファイル・コメントのみファイルでパニックせず 0 件を返すこと。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が Core ファイルを検査し、違反ゼロで通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/features/index/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物を残さないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 03: TypeScript/JS パーサー）への引き継ぎ事項（レキサーの拡張点）
