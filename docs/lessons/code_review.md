# Code Review Lessons

## Git・外部プロセス
- `git` コマンドの終了コード判定 → `exit 128` は非 Git だけでなく `detected dubious ownership`（`safe.directory`）等の致命的エラー全般で返るため、`ErrNotGitRepo` への分類は `stderr` メッセージ（`not a git repository` 等）で行い、その他の `128` は原因を失わないエラーとして返す。

## CLI・フラグ解析
- `flag.FlagSet` による任意順序パースの `--` 判定 → `remaining[consumed-1] == "--"` だけを見ると `--lang -- x` のように値として消費された `--` を誤認するため、消費済みトークンを `fs.Lookup` と `IsBoolFlag` で辿ってターミネータか値かを区別する。
- サブコマンドの `-h` / `--help` 出力 → 既定の `flag.FlagSet.Usage` が `deps.Stderr` にも書き出されるのを防ぐため、`fs.Usage = func() {}` を設定して `stdout` のみに使い方を出力する。

## テストの環境独立性・OS 差異
- 非 Git ディレクトリや親方向マーカー探索のテスト → `t.TempDir()` の上位ディレクトリに `.git` や `.shiori/` がある環境で結果が変わらないよう、Git テストには `GIT_CEILING_DIRECTORIES` を設定し、親方向探索には探索上限（ceiling）を注入できるようにする。

## 仕様チェックリスト運用
- フェーズ完了時の `docs/specs/001_initial_mvp.md` 更新 → 当該フェーズで満たした項目を `- [x]` に更新し、後続フェーズ担当の項目は未チェックのまま残す。

## ファイル I/O・排他ロック・走査
- stale ロックの回収失敗時の制御 → 削除失敗を握りつぶして即 `continue` するとタイムアウト判定を通らず無限ループするため、削除成功（または `os.IsNotExist`）のときだけ即時再試行し、失敗時は通常の待機・タイムアウトへフォールバックする。
- `.gitignore` 走査・読込のエラー処理 → ルート自体の走査失敗や `.gitignore` の読込失敗を握りつぶすと除外規則が無視され意図しないファイルが露出するため、`E_IO_FAILURE` として明示的に返す（スキップを許す範囲は読取不可なサブディレクトリのみに限定し設計書へ明記する）。
- ファイル走査・検査中の `stat` / `Lstat` 失敗 → `os.ErrNotExist`（および途中の非ディレクトリによる `syscall.ENOTDIR`）以外のエラーを握りつぶしてスキップすると、差分同期の削除判定がそのファイルを削除扱いしてシンボルが黙って消失するため、`E_IO_FAILURE` として返す。
- パス正規化の責務（Infra / Core 境界） → Core 側で `path.Clean` 等を独自実装すると Infra の正規化とずれて `--staged` 削除判定等のキーが不一致になるため、POSIX 相対パスへの正規化は Infra 層に一本化し Core に `path` を持ち込まない。

## パーサー・字句解析
- `go/parser.ParseFile` の解析モード → `parser.AllErrors` を指定しないと異なる行の構文エラーが 11 件を超えた時点で解析が打ち切られ空の `*ast.File` が返るため、部分構文エラー耐性を保つには `parser.AllErrors` を必ず付与する。
- 閉じないデリミタで EOF に達したときの終了行 → 末尾が `\n` のファイルでは EOF 時点の現在行が `totalLines + 1` になるため、最後に読んだバイトが `\n` なら `line - 1`（ただし `>= startLine`）を返して `1 <= start <= end <= totalLines` を維持する。
- 文脈依存キーワード（TS/JS の `module` / `namespace` 等）の宣言スキップ → キーワード一致だけで `{` / `;` まで飛ばすと `module.exports` や `import module from 'x'` で後続宣言を巻き込むため、同一行に宣言固有の後続構文（識別子＋`{` や文字列リテラル）がある場合のみ宣言としてスキップする。
- 抽出対象外の変数宣言（TS/JS の `let` / `var` 等）の処理 → キーワードを無視して通常走査へ戻すと右辺の関数式・クラス式をトップレベル宣言として誤抽出するため、文末規則で文全体を読み飛ばす。
