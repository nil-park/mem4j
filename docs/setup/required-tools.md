# 필수 도구

이 저장소에서 작업할 때 필요한 CLI 도구 목록.

| 도구     | 용도                                                                         | 버전 확인          |
| -------- | ---------------------------------------------------------------------------- | ------------------ |
| `make`   | Makefile 타깃(`make format`, `make test`, `make install`) 실행               | `make --version`   |
| `npx`    | `make format`이 호출하는 Prettier 실행 (Node.js에 번들)                      | `npx --version`    |
| `go`     | `cmd/mem4j` 빌드와 테스트(`make install`, `make test`). 1.27 이상            | `go version`       |
| `uv`     | 한국어 문체 검사(`make format`)와 `dataset/` 스크립트 실행. Python 3.11 이상 | `uv --version`     |
| `claude` | Claude Code CLI. Claude Code 훅의 동작 확인                                  | `claude --version` |
| `agy`    | Antigravity CLI. `agy` 훅의 동작 확인                                        | `agy --version`    |
| `codex`  | Codex CLI. Codex 훅의 동작 확인                                              | `codex --version`  |
