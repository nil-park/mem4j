# Claude Code 문서

이 리포지토리가 의존하는 Claude Code 훅과 `claude -p` 헤드리스 실행 스펙의 SoT는 아래 공식 문서다.

## 원문을 받아서 읽는다

`WebFetch`는 원문을 주지 않는다. URL을 가져온 뒤 작은 모델이 질문에 답하고, 돌아오는 것은 그
답변뿐이라 문서에 있는 필드가 없다고 나올 수 있다. 원문을 보려면 `curl`로 받는다.

```bash
curl -sL --create-dirs https://code.claude.com/docs/en/hooks.md -o .spec-docs/claude-hooks-original-$(date +%y%m%d).md
```

`curl`로 받은 원문은 `.spec-docs/` 디렉터리에 저장한다. 파일명 끝의 `YYMMDD`가 확인 시점이다.

`.spec-docs/`에 받은 지 15일이 지나지 않은 원문이 있으면, 사용자가 다시 받으라고 지시하기 전에는 새로 받지 않고 그 파일을 읽는다.

## 문서 목록

| 주제          | URL                                              | 볼 때                                                            |
| ------------- | ------------------------------------------------ | ---------------------------------------------------------------- |
| 훅            | https://code.claude.com/docs/en/hooks.md         | `cmd/mem4j/`의 훅 이벤트 입출력 처리 코드를 고칠 때              |
| CLI 레퍼런스  | https://code.claude.com/docs/en/cli-reference.md | `internal/claudecli/`의 `claude -p` 플래그나 옵션을 고칠 때      |
| 헤드리스 실행 | https://code.claude.com/docs/en/headless.md      | `internal/claudecli/`의 비대화형 호출·JSON 출력 스키마를 고칠 때 |
