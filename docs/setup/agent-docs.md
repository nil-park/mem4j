# 에이전트 공식 문서

Claude Code, Antigravity CLI(`agy`), Codex의 훅, CLI, 지침 파일을 확인할 때 읽는 공식 문서다.

## 공식 문서 인덱스

`llms.txt`에서 주제를 찾고, 인덱스가 가리키는 `.md` 링크에서 Markdown 원문을 읽는다.

- [Claude Code](https://code.claude.com/docs/llms.txt)
- [Antigravity](https://antigravity.google/docs/llms.txt)
- [Codex](https://developers.openai.com/codex/llms.txt)

## 작업별 참고 문서

### Claude Code

- `cmd/mem4j/`에서 훅 이벤트와 JSON 입출력 형식을 확인한다. [훅 레퍼런스](https://code.claude.com/docs/en/hooks.md)
- `internal/claudecli/`에서 `claude -p`에 전달하는 플래그와 옵션을 확인한다. [CLI 레퍼런스](https://code.claude.com/docs/en/cli-reference.md)
- `claude -p`의 비대화형 실행 방식과 JSON 출력 형식을 확인한다. [프로그래밍 방식으로 실행하기](https://code.claude.com/docs/en/headless.md)

### Antigravity CLI (`agy`)

- `agy-session-start`, `agy-pre-invocation`이 처리하는 이벤트와 입출력 형식을 확인한다. [훅](https://antigravity.google/docs/hooks.md)
  - 설치한 버전에서 훅 동작이 어떻게 바뀌었는지 확인하려면 `agy changelog`를 실행한다.
- `AGENTS.md`를 읽는 범위와 규칙 파일의 프런트매터 형식을 확인한다. [규칙](https://antigravity.google/docs/rules.md)
  - `agy` 내장 가이드가 규칙 문서로 `rules-workflows`를 안내하면 웹 문서의 `rules.md`를 읽는다. 내장 문서는 `~/.gemini/antigravity-cli/builtin/skills/agy-customizations/docs/`에 있다.

### Codex

- Codex 홈과 리포지토리에서 `AGENTS.md`를 찾는 순서를 확인한다. [AGENTS.md 지침 검색 순서](https://learn.chatgpt.com/docs/agent-configuration/agents-md.md)
- CLI 명령과 플래그를 확인한다. [CLI 레퍼런스](https://learn.chatgpt.com/docs/developer-commands.md?surface=cli)
- 훅 이벤트, JSON 입출력 형식, 등록 경로를 확인한다. [훅](https://learn.chatgpt.com/docs/hooks.md)
- 샌드박스와 승인 정책을 확인한다. [승인 및 보안](https://learn.chatgpt.com/docs/agent-approvals-security.md)

### Sign in with ChatGPT (SIWC)

- `internal/siwc/`와 `internal/claudecli/query_siwc.go`의 OAuth 흐름, 토큰 갱신, 폐기, Responses API 제약을 확인한다. [SIWC 오픈소스 토큰 공유](https://developers.openai.com/siwc/token-sharing-open-source)

## Markdown 원문 저장

`.spec-docs/`에 받은 지 15일이 지나지 않은 원문이 있으면 그 파일을 읽는다. 사용자가 다시 받으라고 지시하면 새로 받는다.

필드명이나 코드 예제를 대조할 때는 리포지토리 루트에서 Git Bash의 `curl`로 Markdown 원문을 받는다. 파일명 끝의 `YYMMDD`는 원문을 받은 날짜다. Git은 `.spec-docs/`를 추적하지 않는다.

```bash
curl -fsSL --compressed --create-dirs https://code.claude.com/docs/en/hooks.md -o ".spec-docs/claude-hooks-original-$(date +%y%m%d).md"
curl -fsSL --compressed --create-dirs https://antigravity.google/docs/rules.md -o ".spec-docs/agy-rules-original-$(date +%y%m%d).md"
curl -fsSL --compressed --create-dirs https://learn.chatgpt.com/docs/agent-configuration/agents-md.md -o ".spec-docs/codex-agents-md-original-$(date +%y%m%d).md"
```
