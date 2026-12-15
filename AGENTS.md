# AGENTS.md

## 리포지토리

- 원격 저장소: https://github.com/nil-park/mem4j

## 필독 문서

- [README.md](README.md): 전체 개요와 문서 목록을 담고 있으므로 가장 먼저 읽는다.
- [docs/architecture/mem4j-key-ideas.md](docs/architecture/mem4j-key-ideas.md): 최상위 설계 문서이며 사용자 확인 없이 수정하지 않는다.
- [docs/setup/claude-docs.md](docs/setup/claude-docs.md): 이 리포지토리의 기반이 되는 Claude Code 스펙 문서의 구성과, 요약본 대신 원문을 조회하는 방법을 안내한다.
  - 훅 처리 코드나 `internal/claudecli/`의 `claude -p` 호출을 고치기 전에 해당하는 스펙 원문을 먼저 읽는다.
  - 원문을 다시 조회해야 하는 시점은 이 문서에 적혀 있다.
- [docs/setup/agy-docs.md](docs/setup/agy-docs.md): agy 스펙 문서의 구성과 원문 조회 방법을 안내한다.
  - agy 훅 처리 코드나 `AGENTS.md`를 고치기 전에 해당하는 스펙 원문을 먼저 읽는다.
  - 원문을 다시 조회해야 하는 시점은 이 문서에 적혀 있다.

## 언어

- `AGENTS.md`, 이슈, `docs/` 아래의 모든 문서는 한국어로 쓴다.
- 커밋 메시지, PR 제목과 본문은 영어로 쓴다.

## 작업 기준

- 문서·코드 작성 기준, 브랜치와 PR 규약, 작성-리뷰 사이클 같은 작업 기준은 mem4j 스코프에서 불러온다.
- 한국어 문체 검사기는 `scripts/anti-claudeism/`에 두고 `make format`에서 실행한다.
  - `anti_claudeism.py`와 `claudeism-dictionary.json`을 갱신할 때는 claude-workflow-kit의 부트스트랩 템플릿과 대조한다. 검사 안내는 mem4j의 `한국어 문체 교정` 스코프를 가리키게 한다.
  - 검사기를 저장소 루트에서 직접 실행할 때에도 `--project-dict scripts/anti-claudeism/project-dictionary.json`을 넘긴다.
  - 에이전트가 추가한 `quote` 예외에는 `"confirmed": false`를 기록하고, 사용자가 확인한 뒤에만 `true`로 바꾼다. 검사기는 이 값과 관계없이 예외를 적용한다.

## 개발 규약

- 세션의 첫 프롬프트에서 `git ls-files --cached --others --exclude-standard`를 실행해 최신 파일 목록을 확인한다.

## 포매팅

- Go 소스는 `gofmt`로, Markdown·JSON·YAML 파일은 Prettier로 포매팅한다.
  - 파일을 고친 뒤에는 `make format`을 실행한다.
- `main`에 커밋하기 전이나 PR의 마지막 단계에서 `make format`을 한 번 실행해 포매팅 변경만 따로 커밋하지 않도록 한다.
- `make format`은 저장소의 한국어 문체와 사용하지 않는 `quote` 예외도 검사한다.
- Prettier Markdown 주의 사항: 줄바꿈한 산문 줄이 `+`, `-`, `*`로 시작하면 Prettier가 그 기호를 목록 기호로 읽는다.
  - 이어지는 줄을 이 기호로 시작하지 않는다(예: 줄 앞에 `+` 대신 `및`을 쓴다).
  - 기호로 시작하면 Prettier가 하위 불릿으로 바꿔 의미가 달라진다.
