# Phase 01b: 共通基盤（後半）— ファイル I/O・排他ロック・ignore 評価

## 1. 参照ドキュメント（実装前に必ず読むこと）
* `CORE.md`
* `docs/design/01_project_overview.md`
* `docs/design/02_data_modeling.md`
* `docs/design/03_architecture.md`
* `docs/design/04_architecture_rules.md`
* `docs/specs/001_initial_mvp.md`

## 2. 前フェーズからの引き継ぎ
* Phase 01 で `go.mod`、`cmd/shiori/main.go`、`internal/cli/app.go`（`Run(args, Deps)`・任意順序のフラグ解析）、`internal/archtest/arch_test.go`、`internal/shared/{apperr,clock,gitclient,pathutil}` が実装・検証済み。
* `clock.FakeClock` は `Sleep(d)` で `Now()` が進む。`pathutil.IsProtected` で保護パスを判定できる。

## 3. 今回の実装タスク

### 3.1 `internal/shared/osfs`
* CRLF → LF 正規化ヘルパーと総行数カウント（02 §1「総行数」の定義: 0 バイトは `0`、末尾改行の後に空行を数えない）。
* アトミック書き込み `WriteFileAtomic(path, data, sleeper)`: 置換先と同じディレクトリに一時ファイル作成 → `Write` → `Sync` → `Close` → `os.Rename`。`os.Rename` の失敗は最大 10 回・`10ms` 間隔で `Sleeper` 経由でリトライし、最終的に失敗したら一時ファイルを削除して `E_IO_FAILURE`。
* 排他ロック（`.shiori/index.lock`、02 §2.3）:
  * `os.OpenFile(..., os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)` で作成し、JSON `{"pid":..., "created_at_unix_nano":...}` を書いてすぐ `Close`。
  * 既存ロックがある場合は `50ms` ごとに `Sleeper.Sleep` して再試行し、`Clock.Now()` で 3 秒経過したら `E_LOCK_TIMEOUT`。
  * stale 判定 `now - created_at >= 10s`（JSON 解析不能時はファイル mtime）。回収は削除直前に再読込し、内容が stale と判定したものと一致するときだけ削除する。
  * 解放はロックファイル削除（アトミック書込と同じリトライ）。

### 3.2 `internal/shared/ignore`
* `.gitignore` パターン評価（コメント `#`、空行、否定 `!`、ディレクトリ末尾 `/`、先頭 `/`（そのファイルのディレクトリ基準）、ワイルドカード `*` / `**` / `?`、`\#` エスケープ）。ルートと各サブディレクトリの `.gitignore` を、そのディレクトリ基準で評価し、深い方が後勝ち（02 §4.2「`.gitignore` の評価範囲」）。
* デフォルト除外ディレクトリ（`.git`, `.shiori`, `node_modules`, `target`, `dist`, `build`, `vendor`, `.next`, `.turbo`）および標準ノイズファイル（`*.lock`, `package-lock.json`, `Cargo.lock`, `go.sum`, `*.min.*`, `*.svg`）。否定パターンでもデフォルト除外ディレクトリと保護パス（`pathutil.IsProtected`）は再包含しない。
* 異常ファイル判定（入力はサイズと先頭部分のバイト列）: `0 bytes`、`> 1MB (1,048,576 bytes)`、NUL バイト含むバイナリ、先頭 5 行（5 行未満なら存在する行）の平均 rune 数 `> 500` の minified。

## 4. テスト要件
* `osfs`:
  * アトミック書込（内容一致・一時ファイル残留なし）、`Rename` 失敗を差し替え可能な関数で注入したリトライ（9 回失敗後に成功／10 回すべて失敗で `E_IO_FAILURE` と一時ファイル削除）を `NoopSleeper` で検証。
  * CRLF/LF 混在の行数一致、`""`→0・`"a"`→1・`"a\n"`→1・`"a\nb"`→2・`"a\r\nb\r\n"`→2。
  * ロック取得・解放、`FakeClock` を `Clock` と `Sleeper` の両方に渡した 3 秒タイムアウト（`E_LOCK_TIMEOUT`、終了コード `4`）、10 秒 stale 回収（9.99 秒では回収しない／10 秒で回収）、JSON 破損ロックの mtime フォールバック。実時間を 1 秒も待たないこと。
* `ignore`: `.gitignore` 各種パターン（否定・`**`・先頭 `/`・ディレクトリ `/`・サブディレクトリの `.gitignore`）、否定で `.env` や `node_modules/` を再包含できないこと、標準ノイズ、0B / 1,048,576B（対象）/ 1,048,577B（除外）/ バイナリ / minified（平均 500 文字は対象・501 文字は除外）。
* **アーキテクチャ検査**: `internal/archtest/arch_test.go` が通過すること。

## 5. 完了条件
* 開発中は変更したパッケージのテストだけを `-v` なしで回す（例: `go test ./internal/shared/osfs/ ./internal/shared/ignore/`）。
* 仕上げに `go build ./...` と `reifu hook verify`（`gofmt -s -w .`・`go vet ./...`・`go test ./...` を実行する）を 1 回ずつ実行し、通過すること。`reifu hook verify` と別に `go test ./...` を重ねて回さない。
* 修復が必要な場合は 3 段階エスカレーション修復（上限 9 回）に従い、テスト改ざんは厳禁。未解決時は `BLOCKED_REPORT.md` を出力して終了する。
* 不要な一時ファイル・ビルド成果物を残さないこと。実時間を待つテストを書かないこと。

## 6. 完了時の出力
完了報告に以下を含めること：
1. 作成・変更したファイル一覧
2. 実行した検証コマンドの結果
3. 次フェーズ（Phase 02: インデックスモデル・共通レキサー・Go パーサー）への引き継ぎ事項
