# 필수 도구

이 저장소에서 작업할 때 필요한 CLI 도구 목록.

| 도구     | 용도                                                                        | 버전 확인          |
| -------- | --------------------------------------------------------------------------- | ------------------ |
| `make`   | Makefile 타깃(`make format`, `make test`, `make install`) 실행              | `make --version`   |
| `npx`    | `make format`이 호출하는 Prettier 실행 (Node.js에 번들)                     | `npx --version`    |
| `go`     | `cmd/mem4j` 빌드와 테스트(`make install`, `make test`). 1.27 이상           | `go version`       |
| `uv`     | `dataset/` 스크립트 실행(`uv run python dataset/dump.py`). Python 3.11 이상 | `uv --version`     |
| `claude` | Claude Code CLI. 백그라운드 워커와 판정 모델(`claude -p`) 실행              | `claude --version` |
