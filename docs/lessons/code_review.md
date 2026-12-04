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
