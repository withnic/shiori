# 01_project_overview — shiori

> 常に最新の全体像を保つ正本（`prompts/phase0.md` で初回作成し、機能追加時は `prompts/add_feature.md` で更新する）。

## 1. プロジェクト概要と目的

* **目的**: AI コーディングエージェント（Claude Code / Codex CLI / Gemini CLI / Antigravity）によるリポジトリ探索のトークン消費量を大幅に削減する、Go 製シングルバイナリ CLI ツール『栞（shiori）』を提供する。
* **想定ユーザー / 利用環境**: AI コーディングエージェントおよびそれを運用する開発者。Windows 11（PowerShell / cmd）、WSL2 / Linux、macOS 上のローカル開発リポジトリ。
* **解決する課題**:
  1. **探索トークンの爆発とノイズ混入**: 素の `rg` や `grep` を AI に直接実行させると、ロックファイル・ビルド成果物・minified ファイル・大量の重複ヒットにより数万トークンを一瞬で消費する。
  2. **全体コードマップ丸読みの非効率**: リポジトリ全体の構造を 1 ファイルに書き出して丸読みさせる方式は、初期入力コストが探索コストを上回りコンテキストを圧迫する。
  3. **インデックス陳腐化による再探索ループ**: 事前生成インデックスが古くなると、AI が誤った行番号を参照して結局ファイル丸読みへフォールバックしてしまう。

### コアコンセプト

1. **「読む地図」ではなく「引く索引」**: インデックスファイル（`.shiori/index.tsv`）の丸読みを避け、`shiori find` で「ファイルパス・開始行〜終了行・総行数・言語・種別・シグネチャ」の 1 行座標だけを引かせる。
2. **2 段階ピンポイント読み出し**: 座標取得後、`shiori slice <file> <start>-<end>` で必要な関数・型定義の範囲だけを抽出させ、ファイル丸読みを回避する（総行数が `80L` 以下の小規模ファイルのみ `all` による全行読み出しを許可）。
3. **ゼロ手動メンテナンス（Lazy Sync ＋ Hook 連動）**:
   * `shiori find` 実行時にファイルメタデータ（および Git 状態）から変更差分を自動検知し、未反映ファイルのみ数ミリ秒で差分更新してから結果を返す（Lazy Sync）。
   * `git pre-commit` フックおよびエージェント完了フック（Claude Code `Stop` / Gemini CLI `AfterAgent` 等）と連動し、セッション間やハンドオフ時にも常に最新の座標を保つ。
4. **Go・TypeScript(JS)・Rust ファーストクラス対応**:
   * Go（標準 `go/token` + `go/parser`）、TypeScript / JavaScript（決定論的字句・ブレース追跡パーサー）、Rust（決定論的字句・ブレース/アイテム追跡パーサー）の 3 言語に対応し、コメント・文字列リテラルを除外した正確な `StartLine`〜`EndLine` を抽出する。

## 2. 全体ワークフロー

### 2.1 導入・初期化フロー

1. リポジトリルート（または配下の任意ディレクトリ）で `shiori init` を実行する。
2. `.shiori/index.tsv` および `.shiori/manifest.json` を初回フルビルドし、`.gitignore` に `.shiori/` を未記載であれば自動追記する。
3. Git リポジトリであれば、フックディレクトリ（`git rev-parse --git-path hooks`）の `pre-commit` に `shiori sync --staged` を冪等マーカー付き・非破壊・非ブロッキング形式で登録する（非 Git 環境・`core.hooksPath` 設定時・`sh` 系以外の既存フックではスキップして手動手順を案内）。
4. エージェント向けの共通ルールスニペットおよびフック連携ガイド（常に終了コード `0` で終わるコマンド例）を出力する（`--with-agent-rules` 指定時は `AGENTS.md` が未存在の場合のみ生成する。既存ファイルは上書き破壊しない）。
5. `find` / `sync` は初期化済み（`.shiori/` あり）のリポジトリでのみ動作し、未初期化なら `shiori init` を案内する。

### 2.2 AI エージェントの標準探索・編集フロー

1. **シンボル・座標検索（1 手目）**: `shiori find <query>` を実行する（内部で Lazy Sync が自動実行され、直前の変更差分も即時反映される）。
2. **座標と総行数の判断**:
   `internal/auth/session.go:45-112 (310L)	go	func	func VerifySession(ctx context.Context, token string) error`
   を受け取り、対象ブロックの行範囲とファイル総行数を把握する。
3. **ピンポイント読み出し（2 手目）**: 総行数 `310L` に対し対象が `45-112` であるため、`shiori slice internal/auth/session.go 45-112` で該当範囲のみ取得する（`<= 80L` の小規模ファイルのみ `shiori slice <file> all` で全行取得可）。
4. **コード横断テキスト検索（補助）**: シンボル以外の文字列・エラーメッセージ検索には、ノイズ除外・1 行文字数上限（`200` 文字）・件数キャップ（`50` 件）を備えた `shiori grep <pattern>` を使用する。
5. **編集後の自動同期**: ファイル編集後は、次回 `shiori find` 時の Lazy Sync、またはターン終了フック・`pre-commit` で `.shiori/index.tsv` が自動更新される。
6. **パスとフラグ**: パス引数はカレントディレクトリにかかわらずリポジトリルート基準（`find` の出力をそのまま `slice` に渡せる）。フラグは位置引数の前後どちらに書いてもよい。

## 3. スコープ定義

| 区分 | 項目 | 内容・仕様 |
| :---- | :---- | :---- |
| **In-Scope** | `shiori init [--with-agent-rules]` | 初回フルインデックス生成、`.gitignore` への `.shiori/` 追記、`pre-commit` フックの安全登録、エージェント向けルール・フック設定スニペット出力（`--with-agent-rules` 時は未存在テンプレート生成） |
| | `shiori sync [--full \| --staged]` | ファイルフィンガープリントおよび Git 差分に基づく高速差分インデックス更新（デフォルトは差分更新、`--full` は全再構築、`--staged` はステージ済み変更対象） |
| | `shiori find <query> [--lang ...] [--kind ...] [--path ...] [--limit 30] [--no-sync]` | Lazy Sync 実行後、座標インデックスを高速検索（スペース区切り AND / `re:` 正規表現、大文字小文字区別なし）。上限超過時は絞り込みヒントを標準エラーへ出力 |
| | `shiori slice <file> <start>-<end> \| all [--context N] [--force]` | 指定行範囲を行番号付きで出力。1 行 `300` 文字上限・範囲 `250` 行上限ガード付き（`<= 80L` は `all` 許可） |
| | `shiori grep <pattern> [path] [--limit 50] [--max-cols 200]` | 純粋 Go 実装による安全テキスト検索。`.gitignore`・標準ノイズ・バイナリ・1MB 超・minified を除外し、行長・件数をキャップ |
| | `shiori doctor` | リポジトリルート・Git 環境・`pre-commit` フック・`.shiori/` 整合性・対象ファイル数・未同期状態の診断 |
| | 対象言語 | Go（`.go`）、TypeScript / JavaScript（`.ts`, `.tsx`, `.js`, `.jsx`, `.mts`, `.cts`）、Rust（`.rs`） |
| | 対象環境 | Windows 11（PowerShell / cmd）、WSL2 / Linux、macOS（サブディレクトリ実行・非 Git 環境フォールバック対応） |
| **Out-of-Scope** | LSP / 型推論 | フル機能 LSP サーバーや型推論・呼び出しグラフ解析（軽量・高速・外部依存ゼロを優先） |
| | インデックス共有 | `.shiori/index.tsv` の Git コミット共有（競合防止のためローカル専用・`.gitignore` 対象） |
| | 他言語パーサー | Python / C++ / Java 等への初期対応（パーサーインターフェースにより将来拡張可能な構造のみ用意） |
| | 外部検索バイナリ依存 | `rg` 等の外部ツールへの実行時依存（純粋 Go 実装で完結させる） |

## 4. 非機能要件・受け入れ基準

* **性能**:
  * 差分更新レイテンシ: **30ms 以内**（変更 1〜10 ファイル時の Lazy Sync / `pre-commit`）
  * フルスキャンレイテンシ: **300ms 以内**（1,000 ファイル規模）
  * 検索応答レイテンシ: **50ms 以内**（`shiori find` のインデックス読込＋フィルタリング）
  * 性能値は目標であり、`go test` では時間をアサートしない（ベンチマークまたは手動で確認する）。
* **安全性・セキュリティ**:
  * パストラバーサルおよびシンボリックリンクによるリポジトリルート外脱出の完全拒否（走査時もシンボリックリンクを辿らない）。
  * `.git/`・`.env` / `.env.*`・`.shiori/` への `slice` / `grep` 直接アクセス拒否、および `grep` の走査結果からの `.env` / `.env.*` 除外。
  * 一時ファイル経由のアトミックリネーム（Windows 共有違反向けリトライ付き）によるインデックス破損防止。
  * 排他ロックファイル（`.shiori/index.lock`、待機タイムアウト 3 秒、stale 回収閾値 10 秒）による並列実行競合制御。
  * バイナリ（NUL バイト含む）・0 バイト・1MB 超・minified（先頭 5 行の平均文字数 > 500 文字）ファイルの自動スキップ。
  * `pre-commit` フックは `shiori` 未導入環境でも人間の `git commit` をブロックしない非ブロッキング実装。
* **配布・実行形態**:
  * Go 1.23+ 標準ライブラリのみ（外部ライブラリ依存ゼロ・CGO ゼロ）のシングルバイナリ（`shiori.exe` / `shiori`）。
* **完了条件（受け入れ基準）**:
  - [ ] Go / TypeScript(JS) / Rust の 3 言語で正確な `StartLine`〜`EndLine` とシグネチャが `.shiori/index.tsv` に抽出される。
  - [ ] `init` / `sync` / `find` / `slice` / `grep` / `doctor` の全サブコマンドが仕様通りの入出力・終了コードで動作する。
  - [ ] `find` 実行時の Lazy Sync により、ファイル編集・追加・削除が手動 `sync` なしで即時反映される。
  - [ ] パストラバーサル・シンボリックリンク脱出・機密ファイルアクセス・過大 `slice` 範囲・並列アクセス競合がテストで防御・検証されている。
  - [ ] `docs/design/04_architecture_rules.md` §5 の依存方向検査（`internal/archtest/arch_test.go`）を含め、`go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...`）がすべて通過する。
