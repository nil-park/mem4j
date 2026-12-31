# mem4j 실행 구조

`mem4j`가 실행 시점에 기억을 전달하고 기록하며 정정하는 구조다. 최상위 설계는 [mem4j 핵심 아이디어](key-ideas.md)를, 그래프 스키마와 기억 구성은 [mem4j 기억 그래프](memory-graph.md)를 따른다.

## 역할

- 메인 세션: 사용자가 맡긴 작업을 수행하며 훅 주입으로 기억을 받는다.
  - 사용자가 요청할 때에만 `mem4j` CLI로 기억을 직접 조회하거나 수정한다.
  - 스스로 기억의 추가·수정을 제안하거나 묻지 않으며, 사용자에게 묻는 기억 관련 질문은 `Instruction` 확인뿐이다.
- 서버: Cloud Run에서 실행하며 다음 역할을 맡는다.
  - 상시 지침과 스코프 목록 조회
  - 프롬프트 회상(`query` 단계, 기억 검색, `decision` 단계)
  - 기억을 검색하고 수정하는 MCP 도구
    - 도구는 `mem4j` 기억 명령마다 하나씩 있으며, 이름은 `scope_list`처럼 명령 이름을 밑줄로 잇는다.
    - `mem4j` 기억 명령도 이 도구를 호출하므로, 명령을 쓰는 메인 세션과 정제 워커는 서버를 거쳐 기억을 조회하고 수정한다.
  - ChatGPT 로그인과 대화 기록 저장
- `query` 단계 모델: 최근 3턴과 현재 프롬프트, 작업 디렉터리, 활성 스코프, 기본 `Entity`, 전체 `Entity` 이름을 보고 조회할 `Entity`와 검색어를 고른다.
- `decision` 단계 모델: 모은 후보 전체를 한 번에 받아 각 기억의 유용성 점수를 반환한다.
- 정제 Job: Cloud Run에서 실행하며, 저장된 대화 하나에 새로 추가된 내용을 정제해 새 기억을 저장하고 기존 기억을 정정한다.
- 오케스트레이터 Job: 30분마다 실행되어, 새 내용이 있는 대화의 정제 Job을 하나씩 실행한다.
- 정제 워커: 메인 세션을 분기해 정제하는 이전 방식이며, 훅에서 시작하지 않는다.

## 회상과 주입

- 훅 주입이 기본 전달 경로다.
  - `SessionStart`에서 병합한 상시 지침(`Instruction`)과 전체 `Scope` 목록을 주입한다.
  - `UserPromptSubmit`(Claude Code, Codex)과 `PreInvocation`(`agy`)에서 훅이 서버에 회상을 요청하고, 받은 기억을 동기로 주입한다.
    - 서버는 프롬프트 원문 검색과 `query` 단계를 병렬 실행하고, 후보를 합쳐 `decision` 단계로 선별해 조건부 `Reminder`와 함께 반환한다.
  - 서버에 연결하지 못하면 지침이나 기억을 주입하지 않고 세션과 프롬프트를 그대로 진행한다.
- `query` 단계가 `Entity`와 검색어를 모두 빈 배열로 반환해도 기본 `Entity`가 있으면 거기에 연결된 기억을 판별한다.
  - 기본 `Entity`도 없을 때에만 `Statement`와 `Event` 조회와 `decision` 단계를 건너뛴다.
- `Reminder`는 원문 의미 검색 결과를 `decision` 단계 없이 주입한다.
- 의미 검색은 `Entity`, `Reminder`, `Statement`, `Event`의 `description` 임베딩 코사인 유사도로 수행한다.
- 직접 경로는 CLI 탐색 명령과 읽기 전용 Cypher 쿼리로 제공하며, 사용자가 요청할 때 메인 세션이 사용한다.

## 훅 연동과 로컬 설정

- CLI 환경의 자동 주입은 `mem4j hook` 서브커맨드로 제공한다.
  - Claude Code
    - `SessionStart`에서 `claude-session-start`를, `UserPromptSubmit`에서 `claude-user-prompt`를 실행한다.
    - `PostToolUse`에서 `claude-post-tool-use`를, `Stop`에서 `claude-stop`을 실행한다.
    - `PreCompact`에서 `claude-pre-compact`를, `SessionEnd`에서 `claude-session-end`를 실행한다.
  - `agy`: `SessionStart`에서 `agy-session-start`를, `PreInvocation`에서 `agy-pre-invocation`을, `Stop`에서 `agy-stop`을 실행한다.
  - Codex
    - `SessionStart`에서 `codex-session-start`를, `UserPromptSubmit`에서 `codex-user-prompt`를, `Stop`에서 `codex-stop`을 실행한다.
    - 컨텍스트를 압축한 뒤에도 상시 지침을 다시 불러온다.
- 머신별 훅 설정은 `~/.config/mem4j/config.json`에서 읽는다.
  - 최상위 키는 `default`와 절대 디렉터리 경로뿐이며, 그 외 키와 객체 안의 알 수 없는 키는 오류로 거부한다.
  - 정규화한 뒤 같아지는 디렉터리 경로 키가 둘 이상이면 오류로 거부한다.
  - `default`는 `scopes`, `entities`, `autoMemory`, `serverUrl`을 선택적으로 가질 수 있는 객체다.
  - 각 경로의 값은 `scopes`, `entities`, `autoMemory`를 선택적으로 가질 수 있는 객체다.
  - `serverUrl`은 `mem4j` 서버 주소다.
    - `https` 주소만 허용하며, 개발용으로 `http://127.0.0.1`을 함께 허용한다.
    - 디렉터리 항목에 적으면 설정 오류로 거부한다.
    - 서버 API Key는 `~/.config/mem4j/.secrets/api-key.txt`에서 읽는다.
  - `autoMemory`는 훅과 워커 활성화 여부다. 경로별 값이 있으면 그 값을, 없으면 `default.autoMemory`를, 둘 다 없으면 참을 쓴다.
    - 거짓이면 상시 지침과 리마인더 주입을 포함한 모든 훅과 워커가 동작하지 않으며, `mem4j` CLI 명령에는 영향이 없다.
    - 작업 디렉터리가 여럿일 때 하나라도 꺼져 있으면 끈다. 세부 동작은 [개발 문서](../development/mem4j.md)를 따른다.
  - 경로 항목은 세션을 시작한 디렉터리가 등록 경로와 정규화한 뒤 같을 때에만 적용한다.
    - Claude Code 훅은 `CLAUDE_PROJECT_DIR` 환경 변수를 우선 사용하고, 값이 없으면 `cwd`를 사용한다.
    - `agy` 훅은 `workspacePaths`를, Codex 훅은 `cwd`를 사용한다.
  - 등록하지 않은 경로에서 새 세션을 시작하면 경고를 보낸다.
    - Claude Code와 Codex는 `source`가 `startup`일 때 최상위 `systemMessage`로 전달한다.
    - `agy`는 `injectSteps`의 `systemMessage` 본문에 경고와 이번 답변 안내 지시를 함께 넣는다.
    - 빈 객체(`{}`)라도 경로 키가 등록되어 있거나 `autoMemory`가 꺼져 있으면 경고를 보내지 않는다.
    - `config.json`을 읽거나 해석하지 못하면 `source`와 관계없이 `SessionStart`마다 같은 통로로 파일 경로와 오류 내용을 알린다.
  - `scopes`: 세션에서 추가하거나 제외할 스코프 목록
    - `default.scopes`는 모든 세션에서 활성화한다(예: 사용자 스코프, `계정@호스트` 형식의 PC 환경 스코프).
    - 이름 앞에 `-`를 붙이면(예: `"-<사용자>"`) 해당 스코프를 제외한다.
    - `default.scopes`와 경로별 `scopes` 모두 앞뒤 공백과 `-` 뒤 공백을 제거한다.
    - 이름이 비어 있는 항목(`"-"`, `"-   "`, `"   "`)은 무시한다.
    - `-`로 시작하는 스코프 이름은 `scope create`와 `instruction recall -scope`에서 거부한다.
    - `default.scopes`를 먼저 적용하고, 같은 배열에서는 적힌 순서대로 적용한다.
    - 작업 디렉터리가 여럿이면 하나에서라도 제외된 스코프는 세션 전체에서 제외한다.
  - `entities`: 항상 후보에 포함하는 기본 `Entity` 목록
    - Claude Code, `agy`, Codex 모두에서 기본 후보 목록으로 사용하며, 의미 검색은 항상 전체 기억을 대상으로 한다.
    - `entities` 키가 없거나 `[]`이면 기본 목록이 없는 상태로 처리한다.
    - `default.entities`가 있으면 모든 디렉터리에 적용한다.
      - 등록하지 않은 디렉터리와 작업 디렉터리를 알 수 없는 경우에도 `default.entities`를 적용한다.
      - 경로별 `entities` 목록은 `default.entities`에 합집합으로 더한다.
    - `-` 빼기 접두 연산자는 지원하지 않는다.
- `autoMemory`가 켜져 있으면 로그인 상태 확인과 사용자 알림을 수행한다.
  - 세션 시작 시 서버에 로그인 상태를 물으며, 상시 지침 조회와 병렬로 확인한다.
    - Claude Code와 Codex는 `source`가 `startup`이나 `resume`일 때 확인하고, `agy`는 매번 확인한다.
    - 로그아웃 상태이거나 요금제 권한이 없으면 `mem4j siwc login` 안내를 기존 경고 통로로 전달한다.
    - 서버 주소나 API Key가 없거나 잘못되었으면 `source`와 관계없이 같은 통로로 설정을 확인하라고 알린다.
    - 등록하지 않은 경로 경고와 함께 해당하면 두 경고를 합쳐 전달한다.
    - 네트워크 오류나 시간 초과처럼 재로그인이 필요하지 않은 오류는 훅 로그에만 남기고 경고를 보내지 않는다.
  - 세션 도중 `query` 단계가 로그아웃이나 요금제 권한 누락으로 실패해도 같은 경고를 전달한다.
    - Claude Code와 Codex는 최상위 `systemMessage`로, `agy`는 이번 답변에 한 줄로 알리라는 지시로 전달한다.
    - 다른 주입 내용이 없어도 경고를 전달한다.
  - 경고는 확인하는 세션 시작마다(재개 포함) 보내며, 같은 세션 안에서는 다시 보내지 않는다.
    - 세션 시작 때 이미 경고했으면 세션 도중에는 보내지 않는다.
    - 이후 `query` 호출이 성공하면 알림 기록을 지우고, 다시 실패하면 한 번 더 알린다.
- 세션별 활성 스코프는 세션 전용 상태 파일에 유지한다.
  - Claude Code는 `<scratchpad_dir>/mem4j-state.json`을 사용한다.
  - `agy`는 `<artifactDirectoryPath>/scratch/mem4j-state.json`을 사용한다.
  - Codex는 `~/.config/mem4j/state/<세션 ID>.json`을 사용한다.
  - 상태 파일은 누적한 `scopes`와 제외할 `excludedScopes`를 함께 저장한다.
  - 활성 스코프는 `(scopes ∪ 설정에서 추가한 스코프) − excludedScopes`로 계산한다.
  - 세션 시작 시 기본 스코프와 디렉터리별 스코프를 상태 파일에 기록한다.
  - `SessionStart`의 전체 스코프 목록에서는 제외 스코프를 뺀다.
  - `agy`의 `PreInvocation`과 Claude Code 및 Codex의 `UserPromptSubmit`은 `excludedScopes`를 최신 설정으로 갱신한다.
    - 짧은 프롬프트에서도 갱신하고, 설정을 읽지 못하면 기존 `excludedScopes`를 유지한다.
  - `claude-user-prompt`와 `codex-user-prompt`는 디렉터리별 추가 스코프를 `scopes`에 저장하지 않는다.
  - `mem4j instruction recall -state <경로> -scope <이름>` 호출 시 제외 스코프는 저장하지 않는다.
    - 제외한 스코프는 표준 오류로 알리고 나머지 스코프만 누적한다.
  - `-state` 없이 `mem4j instruction recall -scope <이름>`을 호출하면 제외 목록과 무관하게 조회한다.
  - Claude Code, `agy`, Codex의 프롬프트 시점 훅은 원문 의미 검색과 `query` 단계를 병렬 실행하고, `decision` 단계를 거쳐 주입한다.
    - `agy`는 서브에이전트(`rootConversationId`가 `conversationId`와 다른 대화)에서 회상을 건너뛴다.
    - `agy`는 컨텍스트 압축(`CHECKPOINT` 수 증가)이 감지되면 서브에이전트에서도 상시 지침을 다시 주입한다.
    - Codex는 피어 메시지와 서브에이전트 등 사용자가 직접 입력하지 않은 턴의 회상을 건너뛴다.
  - 상태 파일은 기본 `Entity` 설정 여부(`entityFilter`)와 설정 기본 목록(`defaultEntities`)을 함께 저장한다.
    - Claude Code, `agy`, Codex 모두 `defaultEntities`를 항상 후보 목록에 포함하며 의미 검색을 제한하지 않는다.
    - 훅은 설정을 정상적으로 읽으면 `entityFilter`와 `defaultEntities`를 현재 디렉터리 결과로 교체한다.
    - 프롬프트 시점에 설정을 읽지 못하면 기존 `entityFilter`와 `defaultEntities`를 유지한다.
    - 설정 기본 목록 가운데 그래프에 없는 이름은 훅 로그(`missingEntities`), 표준 오류, `SessionStart` 주입 본문에 함께 알린다.
    - `defaultEntities`가 비어 있지 않으면 새 기억(`Statement`, `Event`)을 해당하는 기본 `Entity` 하나 이상에도 함께 연결하라는 규칙을 `SessionStart`에 넣는다.
- 프롬프트 시점 훅은 최소 길이 기준을 통과한 입력에만 임베딩과 그래프 조회를 실행한다.
  - 한글을 포함한 입력은 공백과 끝 문장부호를 제외하고 4자 이상일 때 통과한다.
  - 한글이 없는 입력은 공백 기준 2단어 이상일 때 통과한다.
- 훅은 장애 허용(fail-open) 방식으로 동작하며, 설정 누락·인증 실패·네트워크 오류가 발생해도 세션을 중단하지 않고 빈 응답을 반환한다.

## 원격 정제

- 오케스트레이터 Job은 저장된 대화와 정제 기록의 목록만 비교해 정제할 대화를 고른다.
  - 마지막으로 바뀐 지 오래된 대화부터 하나씩 정제하고, 한 번 실행할 때 대화마다 한 번만 시도한다.
  - 정제 Job을 실행하기 전마다 ChatGPT에 연결되는지 확인하고, 실패하면 이번 실행을 끝낸다.
  - 같은 대화의 정제가 연속 3번 실패하면 자동으로 다시 정제하지 않는다.
- 정제 Job은 마지막으로 성공한 지점의 다음부터 정제하고, 실행마다 변경 내역과 모델의 보고를 GCS에 남긴다.

## 백그라운드 워커

- 정제 워커는 메인 세션을 분기해 실행한다.
  - 분기 명령: `claude -p --resume <메인 세션 ID> --fork-session --model <모델> -- "<역할 지침>"`
  - 메인 세션과 같은 모델로 분기하며, 메인 세션이 고티어 모델일 때에만 실행한다.
    - 고티어 모델: Claude Code에서 Opus 이상, `agy`에서 Gemini 4 Neon 이상

## 대화 기록 전송

- 턴이 끝날 때마다 세션 전체의 대화를 트랜스크립트에서 뽑아 서버로 보내고, 서버는 GCS에 세션당 파일 하나로 저장한다.
  - Claude Code, `agy`, Codex의 `Stop`과 Claude Code의 `SessionEnd`에서 백그라운드로 보낸다.
  - 전송에 실패해도 다음 턴에 전체를 다시 보내므로 빠진 내용이 채워진다.
- 세 하네스의 대화를 같은 JSON Lines 형식으로 저장한다.
  - 사용자 프롬프트, 응답과 도구 사용 중간의 멘트, 도구 입력과 출력, `!`로 실행한 명령, 다른 세션의 메시지, 백그라운드 작업 완료 알림을 트랜스크립트에 기록된 순서대로 넣는다.
  - 텍스트의 길이는 자르지 않는다.
  - 훅이 주입한 기억과 지침, 하네스가 넣은 지침, 압축 요약, 추론 내용, 이미지, 토큰 사용량은 넣지 않는다.
- 서버는 저장된 것보다 늦게 읽은 대화만 반영한다.
  - 프롬프트 수가 저장된 것보다 적으면 거부하고 오류 로그를 남긴다. 추출 규칙 버전이 더 높으면 반영한다.
- 다음 대화는 보내지 않는다.
  - 서브에이전트의 대화
  - `autoMemory`가 꺼진 디렉터리의 대화
  - 사용자가 직접 입력한 프롬프트가 없는 대화. 다른 세션의 메시지만 받은 리뷰 세션이 여기에 해당한다.

## 턴 기록

- 턴마다 응답에 나타난 식별자, 저장·정정 내역, 주입된 기억의 실제 사용 여부를 기록한다.
- 컨텍스트 압축 전까지 세션 안에서 이미 주입한 항목은 다시 주입하지 않는다.

## 기억 작성과 수정

- 정제 워커는 `Instruction`을 제외한 모든 노드 유형과 관계를 자율적으로 갱신한다.
  - 세션 컨텍스트에 기본 `Entity` 연결 규칙이 있으면 새 `Statement`와 `Event`에도 같은 규칙을 적용한다.
- 정제 워커가 `Reminder`를 작성하거나 수정할 때에는 프롬프트 임베딩이 잘 매칭되는지와 조건부 instant 지침으로 적절한지를 함께 판단한다.
  - `description`에는 사용자 프롬프트에 작업 의도가 드러나는 구체적인 시점을 적는다.
  - 셸 세부 문법처럼 사용자 프롬프트에 나타나지 않는 조건은 `Reminder`로 만들지 않는다.
  - 세션 동안 항상 지켜야 하는 규칙은 상시 지침(`Instruction`)으로 작성한다.
  - 도구 호출 시점에 검사해야 하는 규칙은 `Reminder` 대신 훅이나 상시 지침으로 처리한다.
- `Instruction` 변경 절차는 다음과 같다.
  - 정제 워커는 해당 `Instruction`이 포함되는 스코프 조합마다 병합 결과를 조회해, 다른 지침과 충돌하거나 문맥이 어긋나지 않는지 점검한다.
  - 정제 워커는 변경을 직접 확정하지 않고 메인 세션에 알린다.
  - 메인 세션은 변경을 반영해 조립한 지침서를 사용자에게 보여 주고 확인을 받는다.
- 정제 워커는 저장하거나 정정한 내역을 세션에 바로 넣지 않고 다음 프롬프트의 알림 블록으로 전달한다.
- 사용자가 요청하면 메인 세션도 같은 규칙에 따라 `mem4j` CLI로 기억을 수정한다.

## 자가 정정

- 정제 워커가 직접 그래프의 오류를 정정하고 유지한다.
- 병합된 지침이 현재 상황과 맞지 않을 때 정정한다.
  - 잘못된 지침이 포함되었거나 필요한 지침이 누락된 경우, 또는 사용자가 메인 세션을 교정한 경우에 실행한다.
- 정정 대상
  - 대화에서 스코프를 잘 식별하지 못하는 `Scope` 설명 수정
  - 같은 의미를 가진 두 스코프 병합
  - 잘못된 스코프에 연결된 지침 이동
  - 틀린 지침 본문 수정
- `Instruction` 본문 정정은 위 확인 절차를 따른다.
- 정제 워커는 관계와 `description`을 수정한 뒤 직접 `recall`을 실행해 기억이 잘 회상되는지 확인한다.
- 노드는 직접 수정하며, 변경 이력은 남기지 않는다.
