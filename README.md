![shiori](docs/assets/shiori.jpg)

# shiori（栞）

AI コーディングエージェント（Claude Code / Codex CLI / Gemini CLI / Antigravity）のリポジトリ探索トークンを削減するための、**Go 1.23+ 標準ライブラリのみ（外部依存ゼロ・CGO ゼロ）** で動く軽量・高速な座標インデックス＆ピンポイント読み出し CLI です。

## 特徴

* **「読む地図」ではなく「引く索引」**: `.shiori/index.tsv` を丸読みせず、`shiori find` / `shiori outline` で必要な関数・型の正確な行範囲（`<path>:<start>-<end> (<total>L)`）だけを即座に引けます。
* **巨大ファイル・巨大関数でもピンポイント読み出し**:
  * `shiori outline <file>`: 数千行のファイルも中身を読まずに目次（全シンボル一覧）だけを確認。
  * `shiori find <query> --read 1 --max-lines 60`: 検索と上位シンボルのコード展開を 1 ターンで完結。
  * `shiori slice f1:10-40 f2:50-90`: 複数ファイル・複数範囲を 1 コマンドでバッチ取得。
  * `shiori grep <pattern> [path] --context 5`: 巨大関数内の行検索＋前後コンテキスト取得。
* **テストファイルのデフォルト除外**: `find` / `grep` ともに本番コードを優先表示（テストを含めたいときだけ `--include-tests`）。
* **ゼロ手動メンテナンス（Lazy Sync ＋ Hook 連動）**: `find` / `outline` 実行時にファイル差分（`mtime` / `size` / SHA-256 先頭 16 桁）を自動検知して数ミリ秒で差分更新。`pre-commit` フックとも非破壊・非ブロッキングで連携します。
* **Go / TypeScript(JS) / Rust 対応**:
  * Go（標準 `go/token` + `go/parser`、部分構文エラー耐性あり）
  * TypeScript / JavaScript（テンプレートリテラル・ジェネリックアロー関数・クラス内メソッド対応）
  * Rust（ネストコメント・生文字列 `r#"..."#`・ライフタイム・`#[...]` 属性・`impl` 内メソッド対応）
* **クロスプラットフォーム＆安全設計**: Windows 11 / WSL2 / Linux / macOS 対応。パストラバーサル・シンボリックリンク脱出・`.git/` / `.shiori/` / `.env*` アクセスを拒否し、アトミック書込＋排他ロックで並列実行時の破損を防ぎます。

## インストール

Go 1.23 以上が必要です。

```bash
go install ./cmd/shiori
```

またはバイナリを直接ビルドします：

```bash
go build -o shiori ./cmd/shiori
```

## クイックスタート

対象リポジトリで `shiori init` を実行します（`.shiori/` の初回構築、`.gitignore` への `.shiori/` 追記、`.git/hooks/pre-commit` の安全登録を行います）。

```bash
# 初期化（未存在なら AGENTS.md も生成する場合は --with-agent-rules）
shiori init

# シンボル検索（テストはデフォルト除外、上位1件のコードも同時に60行まで展開）
shiori find VerifySession --read 1

# 巨大ファイルの目次だけ確認（ファイル本体は読まない）
shiori outline internal/cli/cmd_find.go

# 必要な行範囲だけピンポイント読み出し（複数範囲のバッチ指定も可能）
shiori slice internal/cli/cmd_find.go 42-90
shiori slice internal/cli/cmd_find.go:42-90 internal/cli/cmd_slice.go:15-55

# 小規模ファイル（<= 80L）のみ全行取得
shiori slice internal/cli/cmd_sync.go all

# 巨大関数内の行検索＋前後コンテキスト（ノイズ・テスト自動除外）
shiori grep ResolveSafePath --context 3

# 健全性診断
shiori doctor
```

## サブコマンド一覧

| コマンド | 概要 | 主なオプション |
| :--- | :--- | :--- |
| `shiori init` | 初回インデックス構築、`.gitignore` 登録、`pre-commit` フック登録、ルール出力 | `--with-agent-rules` |
| `shiori sync` | 高速差分同期（変更 0 件時はディスク書込ゼロ） | `--full`, `--staged` |
| `shiori find <query>` | 座標検索（スペース区切り AND / `re:` 正規表現、シグネチャ一致優先） | `--lang`, `--kind`, `--path`, `--limit`, `--read`, `--max-lines`, `--include-tests`, `--no-sync` |
| `shiori outline <file>` | 単一ファイルの全シンボル一覧を行番号順に表示 | `--no-sync` |
| `shiori slice` | 指定行範囲を行番号付きで取得（単一／バッチ両対応、250 行・300 文字ガード） | `--context`, `--force` |
| `shiori grep <pattern> [path]` | `.gitignore`・ノイズ・バイナリ・minified を除外した純粋 Go 検索 | `--limit`, `--max-cols`, `--context`, `--include-tests` |
| `shiori doctor` | リポジトリルート・Git・フック・インデックス整合性・未同期件数の診断 | - |

## AI エージェントとの連携

`shiori init` を実行すると、`CLAUDE.md` / `AGENTS.md` に貼り付ける推奨ルールと、Claude Code（`Stop` フック）/ Gemini CLI（`AfterAgent` フック）の連携ガイドが出力されます。

```markdown
## Repository Exploration Rules (shiori)

- Start with `shiori find <query>` to locate symbol coordinates (`<path>:<start>-<end> (<total>L)`). Add `--read 1`..`3` (`--max-lines 60`) to expand top matches in one turn. Test files are excluded by default; pass `--include-tests` when needed.
- Inspect large files without reading them whole using `shiori outline <file>`.
- Read target ranges with `shiori slice <file> <start>-<end>` or batch multiple ranges in one command: `shiori slice f1:10-40 f2:50-90`. Use `shiori slice <file> all` only for small files (`<= 80L`).
- For text search inside huge functions or noisy repositories, use `shiori grep <pattern> [path] --context 5` (tests excluded by default; built-in Grep tools are also fine for quick literal searches).
- Do not read `.shiori/index.tsv` directly; always query through `shiori find` or `shiori outline`.
```

## 終了コード

| コード | エラーコード | 意味 |
| :--- | :--- | :--- |
| `0` | - | 正常終了（検索 0 件を含む） |
| `1` | `E_INVALID_ARGS` | 引数・フラグ不正、パストラバーサル、保護パスアクセス |
| `2` | `E_NOT_FOUND` | 対象ファイルまたは `.shiori/index.tsv` 未存在 |
| `3` | `E_SLICE_TOO_LARGE` | `slice` 範囲が 250 行超過（または `> 80L` への `all` 指定で `--force` なし） |
| `4` | `E_LOCK_TIMEOUT` | `.shiori/index.lock` 取得が 3 秒タイムアウト |
| `5` | `E_IO_FAILURE` | ファイル I/O・インデックス破損・Git 実行失敗 |

## 開発・テスト

```bash
gofmt -s -w .
go vet ./...
go test ./...
go build ./...
```

設計ドキュメントは `docs/design/` にあります。
