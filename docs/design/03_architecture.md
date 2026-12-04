# 03_architecture — shiori

> 常に最新のシステム構成・依存ルール・セキュリティ境界・設計判断（ADR メモ）を保つ正本。

## 1. 技術スタック・前提

* **プリセット**: `go-cli`
* **言語 / ランタイム**: Go 1.23+（CLI、シングルバイナリ）
* **外部依存方針**: **Go 標準ライブラリのみ（外部依存ゼロ・CGO ゼロ）**。CLI パースは標準 `flag`、Go 構文解析は標準 `go/token` + `go/parser` + `go/ast`、ファイルロックは `os.OpenFile`（`O_CREATE|O_EXCL`）を使用する。
* **リンター / フォーマッター**: `gofmt -s -w .` / `go vet ./...`
* **データストア / 外部連携**: ローカルファイル（`.shiori/index.tsv`, `.shiori/manifest.json`, `.shiori/index.lock`）および任意の `git` コマンド連携（タイムアウト付き・非 Git 環境フォールバックあり）。
* **テストフレームワーク**: Go 標準 `testing` パッケージ（`go test ./...`）。

## 2. コンポーネント分割と依存方向

共通アーキテクチャ規約（`docs/design/04_architecture_rules.md`）の 3 層（Presentation → Core ← Infra）と機能ごとの縦割り（`internal/features/`）に従う。配置は規約の「A. Go」。

```text
cmd/shiori/main.go               # エントリーポイント（DI結線・終了コード制御のみ）
  │
  ▼
internal/cli/                    # [1層目 Presentation] flag 解析・出力整形・終了コード変換
                                 #   cli.Run(args, Deps) int。Deps = {WorkDir, Stdout, Stderr,
                                 #   Clock, Sleeper}。main が os.Getwd・os.Stdout・実時計を渡し、
                                 #   テストは t.TempDir 配下の WorkDir と偽時計を渡す（os.Chdir 不要）
  │
  ▼
internal/features/               # 機能ごとの縦割り（1機能＝1パッケージ）
├── index/                       # インデックス構築・Lazy Sync・init・言語別パーサー
│   ├── model.go, service.go,    #   [2層目 Core] 純粋ロジック・[]byteパーサー（I/O禁止）
│   │   parser*.go, lexer.go
│   └── repository.go            #   [3層目 Infra] index.tsv/manifest.json/.gitignore/hook I/O
├── find/                        # 座標検索（Lazy Sync 連携）
│   └── model.go, query.go,      #   [2層目 Core] クエリ評価・フィルタ・件数キャップ
│       service.go               #   find 側で定義した IndexSource I/F（Sync / Load）を DI で受け取り、
│                                #   main で index のサービスを結線する（find に repository.go は置かない）
├── slice/                       # 行範囲抽出
│   ├── model.go, service.go     #   [2層目 Core] クランプ・context拡張・250行/300文字ガード
│   └── repository.go            #   [3層目 Infra] 境界検証付きファイル読込
├── grep/                        # 安全テキスト検索
│   ├── model.go, service.go     #   [2層目 Core] パターン評価・行長/件数キャップ
│   └── repository.go            #   [3層目 Infra] 走査・ignore/ノイズ/異常ファイル除外
└── doctor/                      # 環境・整合性診断
    ├── model.go, service.go     #   [2層目 Core] 診断項目評価・終了コード判定
    └── repository.go            #   [3層目 Infra] Git/フック/インデックス状態の収集
                                 #   未同期件数は index の書き込みなし差分計画（Plan）を
                                 #   doctor 側 I/F 経由で DI して得る（差分判定ロジックを複製しない）
  │
  ▼（Infra 層および必要な共通型・インターフェースのみ参照）
internal/shared/                 # 2つ以上の機能が使う共通基盤（業務ロジックは置かない）
├── apperr/                      # 統一エラー型・終了コードマッピング（全機能）
├── clock/                       # Clock / Sleeper I/F（index, osfs, テスト用偽時計）
├── pathutil/                    # POSIX正規化・リポジトリルート解決・境界/symlink検証（全機能）
├── osfs/                        # アトミック書込・CRLF正規化・排他ロック（index, slice, grep, doctor）
├── gitclient/                   # git 実行ラッパー（2秒タイムアウト・非Git対応）（pathutil, index, doctor）
└── ignore/                      # .gitignore 評価・標準ノイズ除外・異常ファイル判定（index, grep）

internal/archtest/arch_test.go   # 04_architecture_rules.md §5 依存方向・禁止import/stdout検査
```

### 依存方向の機械検査（`internal/archtest/arch_test.go`）

`go/parser` と `go/ast` を用いて `go test ./...` の一部として毎回自動検証する。

1. **Core 対象ファイル**: `internal/features/<feature>/` 配下のうち `repository.go` と `*_test.go` を除く全 `.go` ファイル。
   * **禁止 import**: `os`, `os/exec`, `io/fs`, `path/filepath`, `net`, `net/http`, `database/sql`, `github.com/spf13/cobra`, および `shiori/internal/shared/osfs`, `shiori/internal/shared/gitclient`, `shiori/internal/shared/pathutil`（ファイルシステムに触れる基盤。Core の POSIX パス文字列操作は標準 `path` を使う）。
   * **禁止呼び出し**: `fmt.Print*`, `os.Stdout`, `os.Stderr`（import の別名を解決して判定する）。
   * ※ `go/token`, `go/parser`, `go/ast` は `[]byte` 入力による純粋メモリ内解析（`parser.ParseFile(fset, filename, srcBytes, mode)`）のため Core で許可する。
   * 検査対象ファイルが 0 件のときも失敗させない（Phase 01 時点では `internal/features/` が未作成）。ただし `internal/features/` が存在するのに 1 件も読めない場合は失敗させる（検査の空振り防止）。
2. **Presentation 対象ファイル**: `internal/cli/` 配下の `*_test.go` 以外の全 `.go` ファイル。
   * **禁止 import**: `database/sql`, `os/exec`。

## 3. ディレクトリ構成

```text
shiori/
├── CORE.md
├── CLAUDE.md
├── AGENTS.md
├── GEMINI.md
├── .reifu.jsonc
├── go.mod
├── cmd/
│   └── shiori/
│       └── main.go
├── internal/
│   ├── archtest/
│   │   └── arch_test.go
│   ├── cli/
│   │   ├── app.go
│   │   ├── cmd_init.go
│   │   ├── cmd_sync.go
│   │   ├── cmd_find.go
│   │   ├── cmd_slice.go
│   │   ├── cmd_grep.go
│   │   └── cmd_doctor.go
│   ├── features/
│   │   ├── index/
│   │   │   ├── model.go
│   │   │   ├── parser.go
│   │   │   ├── lexer.go
│   │   │   ├── parser_go.go
│   │   │   ├── parser_ts.go
│   │   │   ├── parser_rust.go
│   │   │   ├── service.go
│   │   │   └── repository.go
│   │   ├── find/
│   │   │   ├── model.go
│   │   │   ├── query.go
│   │   │   └── service.go
│   │   ├── slice/
│   │   │   ├── model.go
│   │   │   ├── service.go
│   │   │   └── repository.go
│   │   ├── grep/
│   │   │   ├── model.go
│   │   │   ├── service.go
│   │   │   └── repository.go
│   │   └── doctor/
│   │       ├── model.go
│   │       ├── service.go
│   │       └── repository.go
│   └── shared/
│       ├── apperr/
│       ├── clock/
│       ├── pathutil/
│       ├── osfs/
│       ├── gitclient/
│       └── ignore/
├── docs/
│   ├── agents/
│   ├── design/
│   │   ├── 01_project_overview.md
│   │   ├── 02_data_modeling.md
│   │   ├── 03_architecture.md
│   │   └── 04_architecture_rules.md
│   ├── lessons/
│   ├── prompts/
│   └── specs/
│       └── 001_initial_mvp.md
└── prompts/
    ├── README.md
    ├── phase0.md
    ├── add_feature.md
    ├── review.md
    └── phases/
```

## 4. 言語別パーサー設計（`internal/features/index/`）

すべてのパーサーは `Parse(relPath string, src []byte) ([]SymbolEntry, int)` の純粋関数インターフェース（`[]byte` 入力のみ・ファイル I/O なし）を実装する。入力の `\r\n` は事前に `\n` へ正規化して行番号を算出する。

### 4.1 Go パーサー（`parser_go.go`）

* `go/token` + `go/parser`（`src` に `[]byte` を渡す）を使用。`parser.AllErrors` を指定してエラー件数上限（10 件）による途中打ち切りを防ぎ、編集中で一部構文エラーがあっても返却された部分 AST から可能な限りシンボルを抽出する。
* 抽出対象:
  * `*ast.FuncDecl`: 関数（`func`）およびレシーバ付きメソッド（`method`）。`Pos()`〜`End()` の行範囲。
  * `*ast.GenDecl`（`TYPE` / `CONST` / `VAR`）:
    * `TypeSpec`: `*ast.StructType` → `struct`、`*ast.InterfaceType` → `interface`、その他 → `type`。個別の `Spec.Pos()`〜`Spec.End()`。
    * `ValueSpec`: トップレベルの `const` / `var` 宣言（ブロック内の各要素または単一宣言）。1 つの `ValueSpec`（`var a, b = 1, 2`）は 1 エントリ。
* シグネチャ（ソース原文の該当範囲を `NormalizeSignature` に通す）:
  * `func` / `method`: `func` キーワードから本体 `{` の直前まで（本体なし宣言は宣言末尾まで）。
  * `struct` / `interface`: `type <Name>[型パラメータ] struct` / `type <Name>[型パラメータ] interface`（フィールドは含めない）。
  * `type`: `type ` ＋ `TypeSpec` の原文（エイリアス `=` を含む）。
  * `const` / `var`: `const ` / `var ` ＋ `ValueSpec` の原文。
  * グループ宣言 `type ( ... )` / `const ( ... )` 内でも、各 Spec に `type` / `const` / `var` を前置する。

### 4.2 TypeScript / JavaScript パーサー（`parser_ts.go`）

CGO（Tree-sitter）に依存しない決定論的字句＆ブレース深度パーサー。

* **字句スキップ（`lexer.go`）**: `//` 単一行コメント、`/* ... */` 複数行コメント、`'`/`"` 文字列リテラル（エスケープ考慮）、テンプレートリテラル `` `...` ``（ネスト `${ ... }` 内のブレース深度追跡）、正規表現リテラル `/.../`（直前トークンによる除算演算子との区別）。
* **JSX（`.tsx` / `.jsx` / `.js`）**: 式の位置（`(`・`=`・`return`・`=>`・`,`・`?`・`:`・`&&`・`||`・`{`・`[` の直後）に現れる `<識別子` / `<>` を JSX 要素の開始とし、JSX モードで走査する。JSX のテキスト部分では `'` `"` を文字列として扱わず（`<p>Don't</p>` で字句が壊れないように）、`{ ... }` だけを式として再帰的に走査し、`</...>` と `/>` で要素の入れ子を閉じる。属性値の `"..."` / `'...'` は文字列。`.tsx` では `<T,>` / `<T extends ...>` はジェネリクスとして扱う。`.ts` / `.mts` / `.cts` は型アサーション `<T>x` と衝突するため JSX モードを使わない。
* **抽出対象**:
  * トップレベル（深度 `0`。`export` / `export default` / `declare` 以外の修飾は不要）: `function`（`async` / `function*` 含む）, `class`（`abstract` 含む）, `interface`, `enum`（`const enum` 含む）, `type`、および関数を値に持つ `const`（`const <name> = [async] [<T>] (...) [: Ret] => ...`、`const <name> = [async] x => ...`、`const <name> = [async] function ...`）→ `const`。
  * クラス直下（深度 `1`）: メソッド・`constructor`・`get`/`set`（修飾子 `public`/`private`/`protected`/`static`/`async`/`override`/`readonly`/`*` 対応）を `method` として個別抽出。
  * 直前に連続するデコレータ `@name` / `@name(...)` は `StartLine` に含める（Rust のアトリビュートと同じ扱い）。
  * **抽出しないもの**（MVP の割り切り）: 本体のない宣言（オーバーロードシグネチャ・`declare function`・`abstract` メソッド）、クラスフィールド（アロー関数代入を含む）、`let` / `var`、関数以外を値に持つ `const`、`namespace` / `module` とその内側、無名の `export default` 式。
* **範囲の決め方**:
  * `function` / `class` / `interface` / `enum` / `method`: 宣言の開始行〜本体 `{` に対応する `}` の行。
  * **本体 `{` の特定（戻り値型・ジェネリクス対策）**: 引数リストの `)` の後に `:` が続く場合は型位置として `()` `[]` `{}` `<>`（`=>` の `>` は除く）の深度を追跡し、すべての深度が `0` で直前トークンが型の終端（識別子・`}`・`)`・`]`・`>`）のときに現れた `{` を本体開始とする（`function f(): { ok: boolean } { ... }` の 1 つ目の `{` を本体と誤認しない）。宣言名直後の型パラメータ `<T extends { a: 1 }>` 内の `{}` も同様に無視する。
  * **アロー関数**: 深度 `0` の `=>` の**直後のトークン**が `{` ならそれを本体として対応する `}` まで。それ以外（`=> ({ ... })` や `=> a + b`）は式本体として下記の文末規則で終端を決める。
  * **文末規則（`type` と式本体アロー関数）**: `()` `[]` `{}` の深度がすべて `0` の `;`、または深度 `0` の改行で「その行が継続演算子（`=`・`|`・`&`・`,`・`=>`・`?`・`:`・`.`・`+` 等）で終わらず、次の非空行が継続演算子や `.`・`?.` で始まらない」場合、またはファイル末尾。複数行ユニオン型 `type A =\n  | 'a'\n  | 'b';` は `;` の行まで。
* **既知の制限**（テスト対象外として 03 に明記して受け入れる）: 戻り値型が関数型のアロー関数（`(): () => void => {}`）、`if (...) /re/` やブロック直後（`}` の直後）の正規表現リテラル、複数行にわたる `<...>` を含むセミコロンなしの `type` 宣言。

### 4.3 Rust パーサー（`parser_rust.go`）

* **字句スキップ**: `//` 単一行コメント、**ネスト可能な**ブロックコメント `/* ... /* ... */ ... */`、通常/バイト文字列 `"..."` / `b"..."`、生文字列 `r#"..."#` / `br#"..."#`（`#` の個数一致までスキップ）、文字リテラル `'a'` とライフタイム `'a` / `'static` の区別。
  * 文字リテラル判定: `'` の後が `\`（エスケープ。`'\n'`・`'\''`・`'\u{1F600}'`）、または **1 rune**（マルチバイト可）の直後に `'` が続く場合は文字リテラル（`'{'`・`'}'`・`'あ'` を含む）。それ以外はライフタイム／ラベル。`b'{'` はバイトリテラル。
  * `r#` の後が `"` でなく識別子なら生識別子（`r#type`）であり、生文字列として扱わない。
* **アトリビュート対応**: 直前に連続する `#[...]`（間に空白・コメント・doc コメントのみを挟むものも連続とみなす）がある場合、最外アトリビュートの開始行を `StartLine` に含める。内部アトリビュート `#![...]` はアイテムに付けない。
* **抽出対象**:
  * トップレベル（深度 `0`）: `fn`, `struct`（`{...}` またはタプル/ユニットの `;` まで）, `enum`, `trait`, `mod`（`{...}` または外部宣言 `;`）, `type`, `impl`, `macro_rules!`（`{...}` または `(...);`）。
  * `impl` ブロック直下（深度 `1`）: 各 `fn` を個別に抽出。
  * 可視性・修飾子 `pub` / `pub(crate)` / `pub(in path)` / `async` / `unsafe` / `const` / `extern "C"` / `default`、`unsafe impl`、`where` 句（本体 `{` の前の複数行）に対応する。シグネチャは宣言開始（アトリビュートは除く）から本体 `{` または終端 `;` の直前まで。
  * 抽出しないもの（MVP）: `static` / `const` アイテム、`union`、`extern` ブロック内の宣言、`trait` 内のメソッド、関数内の入れ子アイテム。

## 5. セキュリティ境界・OS 差異吸収

1. **ファイル操作境界（`internal/shared/pathutil`）**:
   * すべてのユーザー指定パス（`slice`, `grep`）はリポジトリルート基準に解決し、`filepath.Clean`・`filepath.Rel`・`filepath.EvalSymlinks` でリポジトリルート配下に収まることを検証する。ルートも `EvalSymlinks` 済みの実パスで比較し、Windows では大文字小文字を区別しない。
   * リポジトリ外参照、シンボリックリンクによるルート外脱出、`.git/`・`.shiori/`・`.env` / `.env.*` へのアクセスを拒否する。保護パス判定は要求パスと実パスの両方に、大文字小文字無視・要素末尾の `.`/空白除去で適用する。Windows の UNC・別ドライブ・ドライブ相対・代替データストリーム（`:`）も拒否する（詳細は 02 §3）。
   * インデックス走査・`grep` 走査はシンボリックリンクを辿らない。`grep` 走査は `.env` / `.env.*` を常に除外する。
2. **パス区切り正規化**:
   * ディスク I/O 直前のみ `filepath.FromSlash` を使用し、内部データ（`index.tsv`, `manifest.json`, Core 層）は 100% POSIX `/` 区切りに統一する。Windows と WSL2 の双方から同一リポジトリを扱ってもキーが衝突しない。
3. **改行コード（CRLF / LF）**:
   * 行数カウント・パーサー解析・`slice`・`grep` 出力時は `\r\n` を `\n` に正規化し、OS 間で完全一致する行番号を保証する。
4. **排他ファイルロックとアトミック書き込み（`internal/shared/osfs`）**:
   * `.shiori/index.lock` は `os.OpenFile(..., os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)` で OS アトミックに取得する（外部依存ゼロ・Windows/Linux/macOS 共通）。
   * 待機タイムアウト `3秒`（`50ms` ポーリング）、stale lock 自動回収閾値 `10秒`。時刻・スリープは `internal/shared/clock` 経由で注入可能にする。
   * 一時ファイル（置換先と同じディレクトリ）への書き込み＋`Sync()`＋`Close()` 後に `os.Rename` で置換する。Go の Windows 実装は `FILE_SHARE_DELETE` なしでファイルを開くため、読取中の他プロセスがいると置換が一時的に失敗する。最大 10 回（`10ms` 間隔、`Sleeper` 経由）リトライし、失敗時は一時ファイルを削除して `E_IO_FAILURE`。読み取り側は `os.ReadFile` で一括読込してすぐ閉じる。
   * 書き込み順は `index.tsv` → `manifest.json`（02 §4.1 Step 8）。
5. **サブディレクトリ実行と Git 連携（`internal/shared/gitclient`）**:
   * すべての Git コマンドに `context.WithTimeout(..., 2*time.Second)` を付与する。シェルを介さず固定の引数で実行し、環境変数 `GIT_OPTIONAL_LOCKS=0` を付けて利用者の Git 操作と `.git/index.lock` を奪い合わないようにする。
   * 使うコマンド: `git rev-parse --show-toplevel`、`git rev-parse --git-path hooks`、`git config --get core.hooksPath`、`git diff --cached --name-only --no-renames -z`。
   * サブディレクトリ実行時は 02 §1 の解決順でリポジトリルートを解決する。非 Git 環境・`git` 未インストールでもパニックせず、非 Git 状態を返してディレクトリ走査へフォールバックする。
6. **Hook・`.gitignore` の非ブロッキング・非破壊保証**:
   * フックディレクトリは `git rev-parse --git-path hooks` で解決する。`core.hooksPath` 設定時・シンボリックリンクの `pre-commit`（壊れたリンク含む）・`sh` 系以外のシバンを持つ既存フックには書き込まず、手動手順を出す（02 §4.2）。既存フックの更新は元の権限を維持した一時ファイル経由のアトミック置換で行い、中断による既存フックの破損を防ぐ。
   * `.gitignore` も同様に、シンボリックリンク（壊れたリンク含む）の場合は書き込まず `stderr` に手動追記を案内し、通常ファイルの更新は元の権限を維持した（新規作成時は `0644`）一時ファイル経由のアトミック置換で行う。
   * 追記する行は `command -v shiori >/dev/null 2>&1 && shiori sync --staged || true` とし、`shiori` 未配置環境でも `git commit` を止めない。
   * エージェント完了フックの案内は常に終了コード `0` で終わる形にする（Claude Code `Stop` は終了コード `2` をブロック扱いにする）。

## 6. テスト戦略

1. **単体テスト（高速・実時間待機なし）**:
   * **パーサー**: Go / TS(JS) / Rust の複雑ネスト、コメント内擬似キーワード、TS テンプレートリテラル内 `{}`・ジェネリックアロー関数、Rust 生文字列・ネストコメント・ライフタイム・`#[...]` 属性に対する行番号完全一致テスト。
   * **Core サービス**: インメモリ/モックリポジトリ＋偽時計（`clock.FakeClock`）を使い、Lazy Sync 差分判定（新規・更新・内容同一 mtime 変更・削除）、`find` クエリ/フィルタ/ヒント、`slice` クランプ/context/250 行上限/300 文字切り詰め、`grep` 除外/キャップ、`doctor` 診断をミリ秒で検証。
   * **ロック・リトライ**: `Sleep(d)` で `Now()` が `d` 進む偽時計（`clock.FakeClock`）により、3 秒タイムアウトと 10 秒 stale 回収を実時間待ちゼロで検証。リネームのリトライは何もしない `NoopSleeper` で検証。
   * **アーキテクチャ検査**: `internal/archtest/arch_test.go` により依存方向・禁止 import・標準出力禁止を自動検証。
2. **結合テスト・セキュリティテスト（`t.TempDir()` 使用）**:
   * CLI は `cli.Run(args, Deps)` をプロセス内で呼び、`Deps.WorkDir` でカレントディレクトリを、`Deps.Clock` / `Deps.Sleeper` で時計を差し替える（`os.Chdir` やビルド済みバイナリの起動はしない）。
   * Go / TS / Rust 混在の擬似リポジトリを構築し、`init` → ファイル編集/追加/削除 → `find`（Lazy Sync）→ `slice` → `grep` → `doctor` の一連フローと終了コードを検証。
   * サブディレクトリ実行、非 Git ディレクトリ実行、CRLF ファイル混在、`.gitignore`・バイナリ・1MB 超・minified スキップを検証。
   * パストラバーサル（`../`）、シンボリックリンク脱出、`.env` / `.git/` / `.shiori/` へのアクセス拒否を検証。
   * Git を使うテストは利用者の設定に左右されないよう、`t.Setenv` で `GIT_CONFIG_GLOBAL` を空の一時ファイル、`GIT_CONFIG_NOSYSTEM=1` にする（グローバルの `core.hooksPath` 等でフック登録の結果が変わるため）。`git` が見つからない環境では Git 依存のテストだけ `t.Skip` してよい。
   * シンボリックリンクのテストは `os.Symlink` が失敗する環境（Windows で開発者モードなし等）でのみ `t.Skip` してよい。これ以外の skip・アサーション緩和は禁止。
   * Unix 権限（`0755` 等）の検証は `runtime.GOOS != "windows"` のときだけ行う。
   * 複数ゴルーチン同時 `find` / `sync` 実行テスト（同期後のインデックスが解析可能で全ファイルのエントリを含むことを `go test` で毎回確認する。`-race` は仕上げのフェーズで 1 回だけ実行する）。
   * `-race` は CGO と C コンパイラを必要とする。`go env CGO_ENABLED` が `1` で C コンパイラがある環境でのみ `go test -race` を実行し、ない環境（素の Windows 等）では実行できなかったことと理由を完了報告に書く（失敗扱いにしない）。
   * 性能目標（01 §4）は `go test` で時間をアサートしない（環境差で不安定になるため）。必要なら `Benchmark*` や手動確認で測る。
3. **完了検証コマンド**: 開発中は変更したパッケージのテストだけを回す。仕上げに `go build ./...` と `reifu hook verify`（`.reifu.jsonc` の `workflow.verify_steps` ＝ `gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行する。`reifu hook verify` と別に `go test ./...` を重ねて回さない。

## 7. 設計判断・ハマりどころメモ（ADR）

* `2026-12-04`: **外部依存ゼロ（標準ライブラリのみ）を採用** — クロスプラットフォーム単一バイナリとビルド速度・保守性を優先し、CLI 解析は `flag`、ロックは `O_CREATE|O_EXCL`＋stale 回収、テキスト検索は純粋 Go 実装を採用。
* `2026-12-04`: **`internal/features/` 縦割り 3 層へ統一** — `docs/design/04_architecture_rules.md` に準拠し、`index` / `find` / `slice` / `grep` / `doctor` の 5 機能へ縦割り分割し、`internal/archtest/arch_test.go` で依存方向を機械検査する。
* `2026-12-04`: **ロック TTL と stale 回収閾値の分離** — 待機タイムアウトを `3秒`、クラッシュ残留とみなす stale 回収閾値を `10秒` に分離し、正常処理中のロック誤回収を防ぐ。
* `2026-12-04`: **フラグ位置の自由化** — 標準 `flag` は最初の位置引数で解析を止めるが、エージェントは `find X --lang go` の順で書くことが多いため、残り引数の再解析で任意順序を受け付ける（外部ライブラリは使わない）。
* `2026-12-04`: **パス引数はリポジトリルート基準** — `find` の出力パスをサブディレクトリからそのまま `slice` に渡せるようにする。
* `2026-12-04`: **ヒントは標準エラーへ** — `find` / `grep` の打ち切りヒント・0 件ヒントは標準エラーに出し、標準出力を結果行だけに保つ。
* `2026-12-04`: **未初期化時は自動作成しない** — `find` / `sync` は `.shiori/` がなければ `E_NOT_FOUND`。`.gitignore` 登録なしに `.shiori/` が作られてコミットされる事故を防ぐ。
* `2026-12-04`: **Lazy Sync のロック待ち超過は警告して続行** — エージェントの 1 手目を止めないため、既存インデックスで検索する。明示 `sync` は `E_LOCK_TIMEOUT`。
* `2026-12-04`: **`-race` は環境依存の任意確認** — Windows 既定環境では CGO・C コンパイラがなく実行できないため、並列テスト自体は通常の `go test` で破損ゼロを検証し、`-race` は実行可能な環境の仕上げ確認とする。
