# 02_data_modeling — shiori

> 常に最新のデータ設計・ドメイン用語・永続化仕様・入出力契約を保つ正本。開発中に判明したドメインルールや制約もここへ追記して育てる。

## 1. ドメイン用語・ビジネスルール

| 用語 | 意味・制約 |
| :---- | :---- |
| **リポジトリルート（RepoRoot）** | インデックスおよび相対パスの基準ディレクトリ。解決順は (1) `git rev-parse --show-toplevel` の成功結果（`filepath.FromSlash` で OS パスへ戻す）、(2) カレントディレクトリから親へ遡上して最初に `.shiori/` ディレクトリまたは `.git`（ディレクトリ**またはファイル**。worktree / submodule では `.git` がファイル）を持つディレクトリ、(3) カレントディレクトリ。解決後は `filepath.EvalSymlinks` で実パスに正規化する。 |
| **初期化済み** | リポジトリルートに `.shiori/` ディレクトリが存在する状態。`shiori init` だけが `.shiori/` を作成する。`sync` / `find`（Lazy Sync 含む）は未初期化なら `.shiori/` を作らず `E_NOT_FOUND`（`shiori init` を案内）を返す。 |
| **POSIX 相対パス（RelPath）** | リポジトリルートからの相対パス。OS を問わず `/` 区切り・`path.Clean` 済み（先頭 `/` や `..` を含まない）。タブ・CR・LF を含むパスのファイルは TSV を壊すためインデックス対象外（`grep` では検索対象外）とする。 |
| **総行数（TotalLines）** | `\r\n` を `\n` に正規化した後の行数。0 バイトは `0`。末尾が `\n` なら最後の改行の後に空行を数えない（`"a\nb\n"` も `"a\nb"` も `2`）。パーサー・manifest・`slice`・`grep` のすべてでこの定義を使う。 |
| **文字数** | シグネチャ 160 文字・`slice` 300 文字・`grep --max-cols` は **rune 数**で数える（不正 UTF-8 バイトは 1 バイト 1 文字）。 |
| **シンボルエントリ（SymbolEntry）** | 1 つの関数・型・メソッド・構造体等の位置座標と正規化済み 1 行シグネチャ。`index.tsv` の 1 行に対応する。 |
| **ファイルフィンガープリント（FileFingerprint）** | 差分検知用のファイル状態（`mtime_unix_nano`, `size_bytes`, `hash_prefix`, `total_lines`, `symbol_count`）。`manifest.json` に格納する。 |
| **Lazy Sync** | `shiori find` 実行前に自動で走る軽量差分更新。変更 0 件時はディスク書き込みを行わない。 |
| **小規模ファイル閾値** | `80` 行。総行数が `<= 80L` のファイルは `shiori slice <file> all` で全行取得できる。 |
| **スライス上限** | `250` 行。`--context` 展開後の取得行数が `250` 行を超える場合、`--force` なしでは `E_SLICE_TOO_LARGE` を返す。 |

## 2. エンティティ・永続化設計

リポジトリルート配下の `.shiori/` にローカル専用ファイルを格納する（`shiori init` 時に `.gitignore` へ `.shiori/` を自動登録）。

```text
<repo-root>/
└── .shiori/
    ├── index.tsv      # 座標インデックス本体（1行1シンボル、UTF-8 / LF）
    ├── manifest.json  # ファイル別フィンガープリント管理（UTF-8 / LF）
    └── index.lock     # 排他制御用ロックファイル（待機3秒 / stale回収10秒）
```

### 2.1 座標インデックス（`.shiori/index.tsv`）

1 行 1 シンボルの 4 カラム TSV（タブ `\t` 区切り・UTF-8 BOM なし・LF）。`shiori find` の標準出力フォーマットとしても同一形式を使用する。

```text
<rel_path>:<start_line>-<end_line> (<total_lines>L)\t<lang>\t<kind>\t<signature>
```

出力・格納例:

```tsv
internal/features/index/service.go:24-88 (215L)	go	method	func (s *SyncService) Sync(ctx context.Context, opts SyncOptions) (SyncReport, error)
internal/features/index/model.go:12-22 (215L)	go	struct	type SyncOptions struct
src/parser/ts_scanner.ts:41-119 (340L)	ts	class	export class TypeScriptScanner
src/parser/ts_scanner.ts:55-98 (340L)	ts	method	public scanSymbols(source: string): SymbolEntry[]
crates/engine/src/lib.rs:15-64 (180L)	rs	fn	pub async fn execute_plan(plan: &Plan) -> Result<Report, EngineError>
crates/engine/src/lib.rs:5-13 (180L)	rs	struct	pub struct Plan
```

#### フィールド制約

* `rel_path`: リポジトリルート基準の POSIX 相対パス（`/` 区切り）。
* `start_line` / `end_line`: 1 始まりの閉区間 `[start_line, end_line]`。`1 <= start_line <= end_line <= total_lines`。
* `total_lines`: 対象ファイルの総行数（空ファイルは対象外、最小 `1L`）。
* `lang`: `go` | `ts` | `js` | `rs`
* `kind`:
  * Go: `func` | `method` | `struct` | `interface` | `type` | `const` | `var`
  * TS/JS: `function` | `class` | `method` | `interface` | `type` | `enum` | `const`
  * Rust: `fn` | `struct` | `enum` | `trait` | `impl` | `type` | `mod` | `macro`
* `signature`: シンボル宣言ヘッダを 1 行に正規化した文字列（改行・CR・タブ・連続空白〔Unicode 空白を含む〕を単一スペースに圧縮、前後トリム）。正規化後に **160 文字**を超える場合は先頭 `157` 文字＋`...` にし、`...` を含めて 160 文字以内に収める。
* 行のパース（`index.tsv` 読込）: タブで 4 フィールドに分割し、第 1 フィールドを正規表現 `^(.*):(\d+)-(\d+) \((\d+)L\)$`（`rel_path` 側は貪欲一致。`rel_path` に `:` や ` (` が含まれても右端から確定する）で分解する。フィールド数不一致・数値不正・`1 <= start <= end <= total` 違反・未知の `lang` はインデックス破損とみなす。
* ソート順: `rel_path` 昇順 → `start_line` 昇順 → `end_line` 昇順 → `kind` 昇順 → `signature` 昇順（決定論的出力を保証）。

### 2.2 ファイルマニフェスト（`.shiori/manifest.json`）

```json
{
  "version": 1,
  "updated_at": "2026-12-04T12:00:00Z",
  "files": {
    "internal/features/index/service.go": {
      "mtime_unix_nano": 1796385600000000000,
      "size_bytes": 6420,
      "hash_prefix": "a1b2c3d4e5f60718",
      "total_lines": 215,
      "symbol_count": 6
    }
  }
}
```

### 2.3 ロックファイル（`.shiori/index.lock`）

```json
{
  "pid": 12345,
  "created_at_unix_nano": 1796385600000000000
}
```

* 取得方式: `os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)` による OS アトミック作成。書き込み後すぐ `Close` し、保持中にハンドルを開いたままにしない（Windows で他プロセスの読取・削除を妨げないため）。
* 待機タイムアウト: **3 秒**（`50ms` ポーリング）。経過判定は `Clock.Now()`、待機は `Sleeper.Sleep()` で行う。テストでは `Sleep(d)` で `Now()` を `d` 進める偽時計（`clock.FakeClock` は `Clock` と `Sleeper` の両方を実装）を使う。`Now()` が進まない偽時計と何もしない `Sleeper` の組み合わせではタイムアウトに到達せず無限ループになるため使わない。
* stale lock 自動回収閾値: `now - created_at_unix_nano >= 10秒`（JSON 読取・解析不能時はファイル mtime をフォールバック判定に使用）。回収時は削除直前にロックファイルを再読込し、stale と判定した内容（`pid`・`created_at_unix_nano`）と一致する場合だけ削除して `O_EXCL` 作成を再試行する（別プロセスが回収後に作成した新しいロックを消さないため）。
* 解放: ロックファイルを削除する。Windows の一時的な共有違反に備え、アトミック書込と同じリトライ（§4.1 Step 8）を適用する。

### 2.4 Go ドメインモデル（`internal/features/index/model.go`）

```go
type Language string

const (
	LangGo         Language = "go"
	LangTypeScript Language = "ts"
	LangJavaScript Language = "js"
	LangRust       Language = "rs"
)

type SymbolEntry struct {
	RelPath    string   // POSIX 相対パス ("/" 区切り)
	StartLine  int      // 1-indexed 開始行
	EndLine    int      // 1-indexed 終了行
	TotalLines int      // ファイル総行数
	Lang       Language // 言語識別子
	Kind       string   // シンボル種別
	Signature  string   // 正規化済み1行シグネチャ（最大160文字）
}

type FileFingerprint struct {
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	SizeBytes     int64  `json:"size_bytes"`
	HashPrefix    string `json:"hash_prefix"` // SHA-256 先頭16 hex文字
	TotalLines    int    `json:"total_lines"`
	SymbolCount   int    `json:"symbol_count"`
}

type Manifest struct {
	Version   int                        `json:"version"`
	UpdatedAt string                     `json:"updated_at"` // RFC3339 UTC
	Files     map[string]FileFingerprint `json:"files"`
}
```

## 3. バリデーション・セキュリティ制約

* **CLI 引数の共通規則**:
  * フラグと位置引数は**任意の順序**で受け付ける（`shiori find VerifySession --lang go` と `shiori find --lang go VerifySession` は同じ）。標準 `flag` は最初の位置引数でフラグ解析を止めるため、残り引数に対して解析を繰り返し位置引数を集める。`--` 以降はすべて位置引数として扱う（`-` で始まるクエリ用）。`--name value` と `--name=value` の両方を受け付ける。
  * 未知のサブコマンド・未知のフラグ・位置引数の過不足は `E_INVALID_ARGS`。`shiori`（引数なし）は使い方を `stderr` に出して `E_INVALID_ARGS`。`--help` / `-h` は使い方を `stdout` に出して終了コード `0`。`--version` は `shiori <version>`（既定 `dev`、`-ldflags` で上書き）を `stdout` に出して `0`。
  * `find` の位置引数が複数ある場合は 1 つのスペースで連結してクエリとする（`shiori find verify session` ＝ `"verify session"`）。
  * **パス引数はすべてリポジトリルート基準**（`slice <file>`・`grep [path]`・`find --path`）。カレントディレクトリがサブディレクトリでも、`find` が返した `rel_path` をそのまま `slice` に渡せる。リポジトリ内を指す絶対パスは受け付けてルート相対へ変換する。
* **許可される入力形式**:
  * 対象拡張子（インデックス対象）: `.go`, `.ts`, `.tsx`, `.js`, `.jsx`, `.mts`, `.cts`, `.rs`
  * `find` クエリ: 前後トリム後に非空の文字列（スペース区切り AND、大文字小文字区別なし。先頭 `re:` は正規表現モード、`re:` 以降が空または不正正規表現なら `E_INVALID_ARGS`）。
  * `find --limit`: `1`〜`100`（デフォルト `30`）。範囲外は `E_INVALID_ARGS`。
  * `find --lang`: `go` / `ts` / `js` / `rs` の CSV。`find --kind`: §2.1 の `kind` のいずれかの CSV。未知の値や空要素は `E_INVALID_ARGS`（有効値を案内）。
  * `find --path`: POSIX 正規化したルート相対パス。`..` で始まる・絶対パスは `E_INVALID_ARGS`。パス区切り境界で前方一致する（`--path internal/a` は `internal/a/x.go` と `internal/a` に一致し、`internal/abc/x.go` には一致しない）。
  * `slice` 行範囲: `<start>-<end>`（正の整数）または `all`。`start > end` や非数値は `E_INVALID_ARGS`。
  * `slice --context`: `0`〜`20`（デフォルト `0`）。範囲外は `E_INVALID_ARGS`。
  * `grep --limit`: `1`〜`200`（デフォルト `50`）。`--max-cols`: `20`〜`1000`（デフォルト `200`）。範囲外は `E_INVALID_ARGS`。
* **拒否する入力（境界防御）**:
  * **パストラバーサル / シンボリックリンク脱出**: `slice`・`grep` に渡されたパスはリポジトリルート基準で解決し、`filepath.Clean` + `filepath.Rel` および `filepath.EvalSymlinks` でリポジトリルート配下であることを検証する。比較はルート側も `EvalSymlinks` 済みの実パスで行う（macOS の `/var` → `/private/var` 等で正当なパスを誤拒否しないため）。Windows では大文字小文字を区別せずに比較する。リポジトリ外への参照は `E_INVALID_ARGS`（終了コード `1`）。
  * **Windows 固有の拒否**: 別ドライブのパス、ドライブ相対パス（`C:foo`）、UNC パス（`\\server\share`）、ボリューム名以外に `:` を含むパス（代替データストリーム `file:stream` / `::$DATA`）は `E_INVALID_ARGS`。
  * **保護対象パスへの直接アクセス**: `.git/`、`.shiori/`、`.env`、`.env.*`（任意階層）への `slice` / `grep` アクセスは `E_INVALID_ARGS`（終了コード `1`）で拒否する。判定は要求パスと `EvalSymlinks` 後の実パスの**両方**のパス要素に対して行い（`link -> .env` を拒否）、大文字小文字を区別せず、各要素末尾の `.` と空白を除いて比較する（Windows は `.ENV` や `.env.` を `.env` として開くため）。
  * **`slice` の対象外ファイル**: ディレクトリ、NUL バイトを含むバイナリファイルは `E_INVALID_ARGS`。存在しないファイルは `E_NOT_FOUND`。
  * **異常ファイル（スキャン時自動スキップ）**: サイズ `0 bytes`、サイズ `1,048,576 bytes (1MB)` 超、NUL バイト（`0x00`）を含むバイナリファイル、先頭 5 行の平均文字数が `500` 文字超の minified ファイル（行数が 5 未満なら存在する行の平均）。
* **デフォルト値・境界値の扱い**:
  * `slice` の処理順: (1) 範囲パース → (2) 境界クランプ → (3) `--context` 拡張 → (4) `250` 行上限チェック → (5) 300 文字切り詰めして出力。
  * `slice` の境界クランプ: `start < 1` は `1` にクランプ（`0-10` は `1-10`）、`end > total_lines` は `total_lines` にクランプ。ただし `start > total_lines` は `E_INVALID_ARGS`（0 行ファイルへの範囲指定も同じ）。
  * `slice` の `--context N` 指定時は `[max(1, start-N), min(total_lines, end+N)]` に拡張したうえで `250` 行上限（`end - start + 1 <= 250`）チェックを適用する。`--force` 指定時は上限チェックを行わない。
  * `slice <file> all`: `total_lines <= 80` なら全行出力（0 行ファイルは出力なし・終了コード `0`）。`total_lines > 80` は `--force` なしなら `E_SLICE_TOO_LARGE`、`--force` ありなら全行出力。`all` では `--context` を無視する。
  * `slice` の 1 行あたり文字数上限は `300` 文字（超過時は 300 文字で切り詰め末尾に `... [truncated]` を付与）。

## 4. 状態遷移・処理フロー

### 4.1 差分同期（Lazy Sync / `shiori sync`）状態遷移

| ステップ | 条件 | 期待される挙動 |
| :---- | :---- | :---- |
| **0. 前提確認** | `.shiori/` が存在しない | `E_NOT_FOUND`（`shiori init` を案内）。`index.tsv` / `manifest.json` が存在しない・解析不能・`version` 不一致の場合は `stderr` に注意を出して `--full` 相当の全再構築に切り替える。 |
| **1. 対象ファイル列挙** | リポジトリ配下走査（`--staged` 時は `git diff --cached --name-only --no-renames -z` の結果に限定、非 Git 時は通常走査へフォールバック） | 対象拡張子を収集。デフォルト除外ディレクトリ（`.git`, `.shiori`, `node_modules`, `target`, `dist`, `build`, `vendor`, `.next`, `.turbo`）と `.gitignore` 該当パスを除外。シンボリックリンク（ファイル・ディレクトリとも）は辿らずスキップする。`--no-renames` はリネーム元を削除として得るため、`-z` は非 ASCII パスのクォート（`core.quotePath`）を避けるため。 |
| **2. 異常ファイル除外** | サイズ `0` / `> 1MB` / NUL バイトあり / 先頭 5 行平均 `> 500` 文字 / パスにタブ・CR・LF | 解析対象からスキップ（既存 manifest にあれば削除扱い）。 |
| **3. 変更判定 A（高速スキップ）** | `manifest.json` に存在し、`mtime_unix_nano` と `size_bytes` が完全一致し、記録済み `mtime_unix_nano` が `updated_at - 2秒` より前（`--full` でない） | **未変更**（ハッシュ計算もパースもスキップ）。記録 mtime が `updated_at - 2秒` 以降のエントリは、同じ時刻刻み内の再編集を見逃さないよう（秒精度のファイルシステム対策）Step 4 のハッシュ比較へ回す。 |
| **4. 変更判定 B（内容同一）** | `size_bytes` が一致し（mtime 不一致、または Step 3 で racy 判定）、SHA-256 先頭 16 hex 文字が `hash_prefix` と一致 | **内容未変更**（再パース不要。mtime が異なる場合のみ manifest の `mtime` 更新対象に記録。mtime も同じなら何も記録しない）。 |
| **5. 変更判定 C（再パース）** | 新規ファイル・サイズ不一致・ハッシュ不一致・`--full` 指定 | **再パース対象**に追加。 |
| **6. 変更判定 D（削除）** | `manifest.json` に存在するがディスク上に存在しない（または除外対象になった）。`--staged` 時は列挙されたパスのうち該当するもののみ | **削除対象**に追加（旧シンボルを除去）。 |
| **7. Double-Checked Locking** | 変更・削除・mtime 更新が 1 件以上ある場合のみロック取得 | `.shiori/index.lock` 取得後、`manifest.json` と `index.tsv` を再読込し、Step 1 で得た stat 結果を使って Step 3〜6 の判定を再読込後の manifest に対してやり直す。0 件になれば（別プロセスが同期済み）書き込みをスキップ。マージの基準は必ずロック取得後に再読込した `index.tsv` とする（ロック前の読込結果を使うと他プロセスの更新を失う）。 |
| **8. アトミック保存** | 変更あり | インメモリで既存エントリから変更/削除ファイルを除き、新規パース結果をマージ＆決定論ソート。一時ファイル（同じ `.shiori/` 内）へ書き出し `os.Rename` で置換する。**順序は `index.tsv` → `manifest.json`**（途中で落ちても manifest が古いままなので次回再パースで自己修復する）。Windows で読取中ハンドルとの共有違反に備え、`os.Rename` を最大 10 回（`10ms` 間隔・`Sleeper` 経由）リトライする。変更 0 件時はロック取得もディスク書き込みもゼロ。 |

* `find` の Lazy Sync でロック取得が 3 秒タイムアウトした場合は、`stderr` に `shiori: index is locked by another process; showing possibly stale results` を出して既存の `index.tsv` で検索を続行する（終了コードは検索結果に従う）。明示的な `shiori sync` のタイムアウトは `E_LOCK_TIMEOUT`（終了コード `4`）。
* 読み取り側（`find` の検索・`doctor`）はロックを取らず、`os.ReadFile` で一括読込してすぐハンドルを閉じる（アトミック置換により常に完全なファイルを読む）。

### 4.2 CLI サブコマンド入出力仕様

#### `.gitignore` の評価範囲（`index` / `grep` 共通）
* リポジトリルートと各サブディレクトリの `.gitignore` を評価する（パターンはそのファイルのあるディレクトリ基準）。深いディレクトリの規則が後勝ち。`.git/info/exclude` と `core.excludesFile` は MVP の対象外。
* 対応構文はコメント `#`・空行・否定 `!`・ディレクトリ末尾 `/`・先頭 `/`・`*` / `**` / `?`・`\#` / `\!` エスケープ（文字クラス `[abc]` は MVP 対象外でリテラル文字として扱う）。
* リポジトリルート自体の走査失敗および `.gitignore` の読込失敗は `E_IO_FAILURE` を返す。読取不可なサブディレクトリはスキップして走査を続行する。
* 否定パターン `!` でもデフォルト除外ディレクトリと保護パス（`.git/`, `.shiori/`, `.env`, `.env.*`）は再包含しない。

#### `shiori init [--with-agent-rules]`
* `.shiori/` 作成およびフルインデックス構築（`index.tsv` / `manifest.json`）。再実行時も全再構築し、`.gitignore`・フック登録は冪等に保つ。
* `.gitignore`（なければ作成）に `.shiori/` が未記載なら追記する。`.shiori`・`.shiori/`・`/.shiori`・`/.shiori/` のいずれかの行があれば登録済みとみなす。既存ファイルが改行で終わっていなければ先に改行を足す。既存ファイルが CRLF ならその改行で追記する。更新は元の権限を維持した一時ファイル経由のアトミック置換で行い（新規作成時は権限 `0644`）、`.gitignore` がシンボリックリンク（壊れたリンク含む）の場合は書き込まず `stderr` に `.shiori/` を手動追記するよう案内する。
* Git リポジトリの場合のフック登録:
  * フックディレクトリは `git rev-parse --git-path hooks` で解決する（worktree・submodule では `.git` がファイルのため `.git/hooks` を直接組み立てない）。
  * `git config --get core.hooksPath` が設定されている場合は書き込まず、`stderr` に手動登録の手順を出す（husky 等の管理下・追跡対象ディレクトリを書き換えないため）。
  * `pre-commit` が未存在なら `#!/bin/sh` ＋マーカーブロックで新規作成（LF・権限 `0755`）。既存で 1 行目が `sh` / `bash` / `zsh` のシバン、またはシバンなしなら、既存マーカーブロックを置換、なければ末尾に追記する（更新は元の権限を維持した一時ファイル経由のアトミック置換で行い、内容が変わらなければ書き換えない）。それ以外のシバン（`python` 等）やシンボリックリンク（壊れたリンク含む）の場合は書き込まず `stderr` に手動登録の手順を出す（非破壊）。
  * マーカーブロック: `# >>> shiori pre-commit hook >>>` 〜 `# <<< shiori pre-commit hook <<<` の間に `command -v shiori >/dev/null 2>&1 && shiori sync --staged || true`。
  * 非 Git 環境ではフック登録をスキップし、その旨を出力する。
* エージェント向け利用規約スニペットとフック連携ガイドを標準出力へ表示する。
  * 規約スニペットの必須内容: 1 手目は `shiori find`、2 手目は `shiori slice <file> <start>-<end>`、`all` は `<= 80L` のみ、`.shiori/index.tsv` を直接読まない、テキスト検索は `rg` / `grep` ではなく `shiori grep`。
  * フック連携ガイド（Claude Code `Stop`、Gemini CLI `AfterAgent`）のコマンド例は、同期の成否にかかわらず**必ず終了コード `0`** で終わる形にする（POSIX: `shiori sync >/dev/null 2>&1 || true`、PowerShell: `shiori sync *> $null; exit 0`）。Claude Code の `Stop` フックは終了コード `2` をブロック扱いにするため、`E_NOT_FOUND`（`2`）がそのまま返るとエージェントの停止を妨げる。
  * `--with-agent-rules` 指定時は、ルートに `AGENTS.md` が**存在しない場合のみ**規約スニペットを書いた `AGENTS.md` を作成する。既存なら変更せず、追記すべきスニペットを表示する。
* 結果サマリ（インデックス件数・`.gitignore` 更新有無・フック登録結果）を標準出力へ出す。

#### `shiori sync [--full | --staged]`
* 未初期化なら `E_NOT_FOUND`。`--full` と `--staged` の同時指定は `E_INVALID_ARGS`。
* デフォルトは差分同期。`--full` は全ファイル再パース、`--staged` は Git ステージ済み変更ファイルのみ差分同期（非 Git 環境では通常差分同期にフォールバックし、標準エラーに注意を表示）。`--staged` は作業ツリー上の内容を読む（ステージ済み blob ではない）。
* 同期結果サマリを 1 行で標準出力へ出力: `shiori: synced added=<n> updated=<n> removed=<n> files=<n> symbols=<n>`（`files` / `symbols` は同期後の総数。変更 0 件でも出力する）。

#### `shiori find <query> [flags]`
* フラグ: `--lang <csv>`, `--kind <csv>`, `--path <prefix>`, `--limit <int>`（既定 `30`・上限 `100`）, `--no-sync`
* 未初期化なら `E_NOT_FOUND`。`--no-sync` がない場合、検索前に Lazy Sync を実行する（同期サマリは出力しない）。`--no-sync` で `index.tsv` が未存在なら `E_NOT_FOUND`、解析不能なら `E_IO_FAILURE`。
* クエリ評価: 各エントリの `<rel_path>\t<kind>\t<signature>` を対象とする。デフォルトはスペース区切りの各語がすべて部分一致する AND（大文字小文字区別なし）。先頭 `re:` は `(?i)` 付きの Go 正規表現（RE2）で同じ文字列に照合する。
* 出力順はインデックスのソート順。
* ヒット 0 件時: 標準出力は空、終了コード `0`、標準エラーに `shiori: 0 matches for "<query>". Try broader keywords or 'shiori grep <query>'.` を出力。
* 上限超過時: マッチ行を `--limit` 件だけ標準出力へ出し、**標準エラー**に 1 行だけヒントを出力（標準出力は TSV 行だけに保つ）:
  `... (truncated: showing 30 of 142 matches. Narrow with --path, --lang, or --kind)`

#### `shiori slice <file> <start>-<end> | all [--context N] [--force]`
* 出力形式: 1 行ごと `<line_num>: <content>`（行番号は桁揃えしない。改行は LF 正規化）。1 行 300 文字超は `... [truncated]` を付与。
* 小規模ファイル（`total_lines <= 80`）に `all` を指定した場合は `1`〜`total_lines` を出力。

#### `shiori grep <pattern> [path] [--limit 50] [--max-cols 200]`
* `.gitignore` および標準ノイズ除外（`*.lock`, `package-lock.json`, `Cargo.lock`, `go.sum`, `*.min.*`, `*.svg`, `.git/`, `.shiori/`, `node_modules/`, `target/`, `dist/`, `build/`, `vendor/`, `.next/`, `.turbo/`）と異常ファイル除外を適用した純粋 Go テキスト検索。
* 走査では保護パス（`.env`, `.env.*` を任意階層で）を必ず除外し、シンボリックリンクは辿らない（秘密情報やリポジトリ外の内容を出力しないため）。
* `path` にファイルを明示した場合は `.gitignore`・標準ノイズ除外を適用しない（保護パス・異常ファイル判定は適用する）。ディレクトリの場合はその配下を走査する。
* パターンは大文字小文字区別なしの部分一致（先頭 `re:` で `(?i)` 付き正規表現モード）。
* ファイルは POSIX パス昇順、各ファイル内は行番号昇順で出力する。
* 出力形式: `<rel_path>:<line_num>: <line_content>`（`--max-cols` 超過時は `... [truncated]`）。
* `limit + 1` 件目が見つかった時点で走査を打ち切り、`limit` 件を出力したうえで**標準エラー**に `... (truncated: showing <limit> of <limit>+ matches. Narrow with path or stricter pattern)` を出力する。0 件時は標準出力空・終了コード `0`。

#### `shiori doctor`
* 以下を検査し、人間・AI 双方に読みやすいテキスト形式（1 項目 1 行 `[ok|warn|error|skip] <name>: <detail>`）でレポートを標準出力へ出す:
  1. リポジトリルート解決結果と Git リポジトリ有無
  2. `.shiori/index.tsv` と `.shiori/manifest.json` の存在・構文整合性・総ファイル数・総シンボル数
  3. `.shiori/index.lock` の残留有無
  4. `.gitignore` への `.shiori/` 登録有無
  5. フックディレクトリ（`git rev-parse --git-path hooks`）の `pre-commit` への shiori フック登録有無（Git 環境時）
  6. 現在のディスク状態との差分（未同期ファイル件数。ディスクへは書き込まない）
* 判定と終了コード:

| 状態 | 項目の判定 | 終了コード |
| :---- | :---- | :---- |
| `.shiori/` なし（未初期化） | `error` | `2` |
| `index.tsv` / `manifest.json` が欠落・解析不能・`version` 不一致 | `error` | `5` |
| ロック残留（stale 含む）・`.gitignore` 未登録・フック未登録・`core.hooksPath` 設定あり・未同期ファイルあり | `warn` | `0` |
| 非 Git 環境 | `ok`（フック項目は `skip` と表示） | `0` |
| すべて健全 | `ok` | `0` |

複数該当時は大きい終了コードを採用する（`5` と `2` は同時に起こらない）。

## 5. エラー方針・終了コード

すべての CLI コマンドは統一終了コードと構造化エラープレフィックス（`stderr` 出力: `<ERROR_CODE>: <message>`）を返す。

| 終了コード | エラーコード | 発生条件 | 出力メッセージ指針 |
| :---- | :---- | :---- | :---- |
| `0` | - | 正常終了（検索 0 件も含む） | 標準出力に結果のみ出力（汚染防止） |
| `1` | `E_INVALID_ARGS` | 引数不足・不正フラグ・不正行範囲（`start > end` 等）・パストラバーサル・保護パスアクセス・不正正規表現 | `stderr` に原因と正しい使用法を簡潔に表示 |
| `2` | `E_NOT_FOUND` | 対象ファイル未存在、未初期化（`.shiori/` なし）、`--no-sync` で `.shiori/index.tsv` 未存在 | `shiori init` の実行やパス確認を案内 |
| `3` | `E_SLICE_TOO_LARGE` | `slice` 範囲が `250` 行超過（または `> 80L` への `all` 指定で `--force` なし） | 関数単位の狭い行範囲指定を促す案内 |
| `4` | `E_LOCK_TIMEOUT` | `shiori sync` / `shiori init` で `.shiori/index.lock` 取得が 3 秒タイムアウト（`find` の Lazy Sync では警告して続行） | 並列プロセス競合と `.shiori/index.lock` 確認方法を案内 |
| `5` | `E_IO_FAILURE` | ファイル読込・アトミック書込・インデックス破損・Git 実行失敗 | 対象パスと OS エラー詳細を表示 |
