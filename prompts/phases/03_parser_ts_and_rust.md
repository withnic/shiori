# Phase 03: TypeScript / JavaScript パーサー

> 30 分のステップ制限に収めるため、Rust パーサーは次の `03b_parser_rust.md` に分けた（ファイル名は実行管理のため据え置き）。本フェーズでは Rust パーサーを実装しない。

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`（特に §4.2）
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 02 で `internal/features/index/` に `model.go`, `parser.go`, `lexer.go`, `parser_go.go` とそれらの単体テストが実装済み。
* `lexer.go` の共通字句解析ユーティリティと `ParserRegistry` を活用して TS/JS パーサーを追加する。
  * 正規表現リテラル・JSX は `LexerOptions.CustomSkip` に言語固有のスキップフックを差し込んで処理する（`SkipNonCode`・`SkipBalancedBrace`・テンプレートリテラル補間 `${ ... }` の内側から自動で呼ばれる）。
  * 閉じないブレースで EOF に達した場合、`SkipBalancedBrace` / `SkipBalancedDelim` は `ok=false` とともに `startLine <= endLine <= totalLines` を満たす最終行（末尾が `\n` なら `l.line - 1`）を返すため、そのまま `EndLine` に使っても `index.tsv` の範囲不変条件を壊さない。

## 3. 今回の実装タスク

### 3.1 TypeScript / JavaScript パーサー（`internal/features/index/parser_ts.go`）
* `docs/design/03_architecture.md` §4.2 の仕様に従い、CGO ゼロの決定論的字句＆ブレース深度パーサーを実装する（純粋 `[]byte` 入力のみ）。
* 言語識別子: `.ts`, `.tsx`, `.mts`, `.cts` → `ts`、`.js`, `.jsx` → `js`。
* 字句処理: `//`、`/* ... */`、`'`/`"` 文字列、テンプレートリテラル `` `...` ``（ネスト `${ ... }` 含む）、正規表現リテラル `/.../flags`（直前トークンが式の終端〔識別子・数値・`)`・`]`・`}`〕なら除算、それ以外は正規表現。文字クラス `[...]` 内の `/` は終端にしない）。
* **JSX モード**（`.tsx` / `.jsx` / `.js` のみ。`.ts` / `.mts` / `.cts` では使わない）: 03 §4.2 のとおり。JSX テキスト中の `'` `"` は文字列として扱わず、`{ ... }` だけを式として再帰走査する。`.tsx` の `<T,>` / `<T extends X>` はジェネリクス。
* 抽出対象・範囲の決め方・抽出しないもの・既知の制限は 03 §4.2 に従う。要点:
  * トップレベル: `function` / `class` / `interface` / `enum` / `type` / 関数値の `const`（アロー関数・`function` 式）。`export` / `export default` / `declare` / `abstract` / `async` 修飾に対応。
  * クラス直下（深度 `1`）: メソッド・`constructor`・`get`/`set`（`public`/`private`/`protected`/`static`/`async`/`override`/`readonly`/`*` 対応）→ `method`。本体のないオーバーロード・`abstract` メソッド・クラスフィールドは抽出しない。
  * 本体 `{` の特定: 戻り値型注釈・型パラメータ内の `{}` を本体と誤認しない（03 §4.2「本体 `{` の特定」）。アロー関数は `=>` 直後のトークンが `{` のときだけブロック本体。
  * `type` と式本体アロー関数は 03 §4.2 の「文末規則」で終端を決める。
  * 直前に連続するデコレータは `StartLine` に含める。
  * シグネチャは宣言開始（デコレータは除く）から本体 `{` の直前まで（本体のない `type` / 式本体は宣言全体）を `NormalizeSignature` に通す。

### 3.2 レジストリ登録（`internal/features/index/parser.go`）
* `ParserRegistry` に `.ts`, `.tsx`, `.js`, `.jsx`, `.mts`, `.cts` を登録する（拡張子は大文字小文字を区別しない）。

## 4. テスト要件
* **`parser_ts_test.go`（純粋メモリ内・高速。テーブル駆動で行番号とシグネチャを完全一致で検証）**:
  * `function`（`async`・`export default`）、`class`＋クラス内 `method`/`constructor`/`get`/`set`/`static`、`interface`、`type`（オブジェクト型・1 行ユニオン型・`|` 始まりの複数行ユニオン型・`;` なしの改行終端）、`enum`、通常アロー関数（ブロック本体・式本体・`async x => ...`）、`const f = function () {}`。
  * **重要エッジケース**:
    * ジェネリックアロー関数＋戻り値インラインオブジェクト型（`export const run = <T extends Item>(x: T): { ok: boolean } => { ... }`）の正確な開始・終了行。
    * 戻り値インラインオブジェクト型を持つ `function f(): { ok: boolean } { ... }`。
    * `=> ({ a: 1 })` が式本体として扱われること。
    * テンプレートリテラル内に `${obj.fn({ a: 1 })}` や擬似 `function fake() {}` を含むケース。
    * コメント・文字列・正規表現リテラル `/}/g`・`/[/]/` 内の擬似ブレースやキーワードを無視すること。`a / b / c` を正規表現と誤認しないこと。
    * `.tsx` で `return <p>Don't {"}"} stop</p>;` を含むコンポーネント関数の範囲が正しいこと、`<T,>(x: T) => {}` がジェネリクスとして扱われること。
    * デコレータ付きクラス・メソッドの `StartLine` がデコレータ行になること。
    * オーバーロードシグネチャ（本体なし）が抽出されず、実装本体だけが抽出されること。
    * `.js` / `.jsx` で `Lang == "js"`、`.ts` / `.tsx` / `.mts` / `.cts` で `Lang == "ts"` になること。
    * CRLF 改行入力でも行番号がズレないこと。閉じられていない不正ファイルでパニックしないこと。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が違反ゼロで通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/features/index/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物を残さないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 03b: Rust パーサー）への引き継ぎ事項
