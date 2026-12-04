# Phase 03b: Rust パーサー

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`（特に §4.3）
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 02 / 03 で `internal/features/index/` に `model.go`, `parser.go`, `lexer.go`, `parser_go.go`, `parser_ts.go` とそれらの単体テストが実装済み。
* `lexer.go` の共通字句解析（ネスト可能ブロックコメント・生文字列のオプション）を活用する。
  * Rust の文字リテラル・バイトリテラル（`'{'`・`'\''`・`'\u{...}'`・`b'{'` 等）は `LexerOptions.CustomSkip` で差し込み、`SingleQuoteStrings` は `false` のままにする（ライフタイム `'a` を文字列と誤認させないため）。
  * 閉じないブレースで EOF に達した場合、`SkipBalancedBrace` / `SkipBalancedDelim` は `ok=false` とともに `startLine <= endLine <= totalLines` を満たす最終行（末尾が `\n` なら `l.line - 1`）を返すため、そのまま `EndLine` に使っても `index.tsv` の範囲不変条件を壊さない。

## 3. 今回の実装タスク

### 3.1 Rust パーサー（`internal/features/index/parser_rust.go`）
* `docs/design/03_architecture.md` §4.3 の仕様に従い、決定論的字句＆ブレース/アイテムパーサーを実装する（純粋 `[]byte` 入力のみ）。
* 字句処理: `//`、ネスト可能な `/* ... /* ... */ ... */`、通常/バイト文字列 `"..."` / `b"..."`、生文字列 `r#"..."#` / `br#"..."#`、生識別子 `r#type`（生文字列ではない）、文字リテラル `'a'`・`'{'`・`'\''`・`'\u{1F600}'`・マルチバイト `'あ'`・バイトリテラル `b'{'` とライフタイム／ラベル `'a` / `'static` / `'outer:` の区別（03 §4.3 の判定規則）。
* アトリビュート対応: アイテム直前に連続する `#[...]`（間に空白・コメント・doc コメントのみ）がある場合、最外アトリビュートの開始行を `StartLine` に含める。内部アトリビュート `#![...]` は含めない。
* 抽出対象:
  * **トップレベル（ブレース深度 `0`）**:
    * `[pub(...)] [const] [async] [unsafe] [extern "ABI"] fn <name>` → `fn`（`{` 〜 `}`）
    * `[pub(...)] struct <name>` → `struct`（`{` 〜 `}`、タプル/ユニット構造体は `;` まで。`where` 句対応）
    * `[pub(...)] enum <name>` → `enum`（`{` 〜 `}`）
    * `[pub(...)] [unsafe] trait <name>` → `trait`（`{` 〜 `}`）
    * `[pub(...)] mod <name>` → `mod`（`{` 〜 `}`、外部モジュール宣言 `mod foo;` は `;` まで）
    * `[pub(...)] type <name> = ...;` → `type`
    * `[unsafe] impl [<...>] [Trait for] Type [where ...]` → `impl`（`{` 〜 `}`）
    * `macro_rules! <name>` → `macro`（`{` 〜 `}`、または `(` 〜 `);` / `[` 〜 `];`）
  * **`impl` ブロック直下（ブレース深度 `1`）**:
    * 各 `fn` → `fn`（修飾子 `pub` / `default` / `async` / `unsafe` / `const` 対応、直前の `#[...]` を `StartLine` に含める）
  * 抽出しないもの: 03 §4.3 のとおり（`static` / `const` アイテム、`union`、`extern` ブロック内、`trait` 内メソッド、関数内の入れ子アイテム）。
* シグネチャ: 宣言開始（アトリビュートは除く）から本体 `{` または終端 `;` の直前までを `NormalizeSignature` に通す。

### 3.2 レジストリ登録（`internal/features/index/parser.go`）
* `ParserRegistry` に `.rs` を登録し、3 言語すべてが解決できるようにする。

## 4. テスト要件
* **`parser_rust_test.go`（純粋メモリ内・高速。テーブル駆動で行番号とシグネチャを完全一致で検証）**:
  * `fn`, `struct`（通常・タプル・ユニット）, `enum`, `trait`, `mod`（インライン・外部宣言）, `type`, `impl`＋`impl` 内 `fn`, `macro_rules!`（`{}` 形式・`();` 形式）。
  * **重要エッジケース**:
    * 連続する `#[derive(...)]` / `#[cfg(test)]` / `#[allow(...)]`（間に doc コメントあり）が `StartLine` に含まれ、ファイル先頭の `#![allow(...)]` は最初のアイテムに含まれないこと。
    * 生文字列 `r#"fn fake() { }"#`・`r##" "# } "##`、ネストしたブロックコメント `/* outer /* inner } */ still comment */`、ライフタイム `fn borrow<'a>(s: &'a str) -> &'a str`、文字リテラル `'{'` / `'}'` / `'\''`、生識別子 `let r#type = 1;` でブレース追跡が壊れないこと。
    * 複数行の `where` 句を持つ `fn` / `impl` の範囲とシグネチャ。
    * CRLF 改行入力でも行番号がズレないこと。
    * 途中で閉じられていない不正ファイルでもパニックせず安全終了すること。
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
3. 次フェーズ（Phase 04: `sync` インデックス同期）への引き継ぎ事項
