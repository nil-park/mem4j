# mem4j 개발

이 문서는 `mem4j`의 개발 전제와 플랫폼 제약을 정리한다. 아키텍처는 [mem4j 기억 그래프](../architecture/memory-graph.md)와 [mem4j 실행 구조](../architecture/runtime.md)에서 다룬다.

## 환경별 접근 방식

- CLI 환경에서는 각 CLI가 제공하는 훅을 사용한다.
- Claude 웹과 Gemini 웹 환경에서는 에이전트가 자율적으로 기억에 접근한다.

## CLI 훅 비교

아래 표는 Claude Code 2.1.328 훅 스펙 문서와 agy 훅 스펙 문서(2026-11-19 확인)에 근거한다.

| 항목                             | Claude Code                                                                                                 | agy                                                                                                                                                         |
| -------------------------------- | ----------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `SessionStart`에서 CLI 명령 실행 | 가능. `type: "command"`로 셸 명령을 실행하며, 출력은 첫 프롬프트 전에 컨텍스트로 들어간다.                  | 가능. 핸들러는 `type: "command"`만 지원하며, 출력의 `injectSteps`가 세션 시작 시 대화에 삽입된다.                                                           |
| 사용자 프롬프트 제출 시점 훅     | `UserPromptSubmit`: 프롬프트 제출 직후 Claude 처리 전에 실행된다. 컨텍스트 추가와 프롬프트 차단이 가능하다. | 전용 이벤트 없음. `PreInvocation`이 프롬프트 직후를 포함한 매 모델 호출 전에 실행되며, 입력에 `lastUserInput`이 포함된다. 스텝 주입과 호출 중단이 가능하다. |
| 컨텍스트 압축 뒤 `SessionStart`  | `source: "compact"`로 `SessionStart`가 다시 실행된다.                                                       | 다시 실행되지 않는다.                                                                                                                                       |

Codex CLI 0.180.0에서 `SessionStart`와 `UserPromptSubmit`의 `additionalContext` 주입을 확인했다. Codex도 컨텍스트 압축 뒤 `SessionStart`를 다시 실행한다.

## 훅 전제와 플랫폼 제약

- Claude Code `additionalContext` 제약
  - 길이가 10,000자를 넘으면 Claude Code가 텍스트를 세션 디렉터리 파일로 저장하고 앞 2,000자 미리보기와 경로만 전달한다.
  - `claude-session-start`는 출력이 9,000자를 넘으면 상시 지침 본문을 생략하고 `mem4j instruction recall -state`로 능동 조회하라는 안내만 주입한다.
  - 시스템 명령어 형식의 문구는 프롬프트 인젝션 방어를 유발할 수 있으므로, 훅 출력 머리말은 출처와 사실을 밝히는 서술형으로 작성한다.
  - `~/.claude/CLAUDE.md`와 `~/.gemini/GEMINI.md`에 `<!-- mem4j:start -->`와 `<!-- mem4j:end -->` 관리용 마커 블록으로 `mem4j` 훅 신뢰 선언과 기본 탐색·정정 안내를 배치한다.
- Codex `additionalContext` 제약
  - 기본 한도인 약 2,500토큰을 넘으면 Codex가 전문을 파일에 저장하고 일부만 모델에 전달한다.
  - `UserPromptSubmit`은 `additionalContextLimit`을 10,000으로 지정한다.
- `agy` `PreInvocation` 중복 호출 방지
  - 한 턴 안에서 도구를 여러 번 호출하면 `PreInvocation`도 매 호출마다 실행된다.
  - `agy-pre-invocation`은 세션 상태 파일(`mem4j-state.json`)에 마지막으로 처리한 사용자 입력 위치를 기록해, 같은 턴의 후속 모델 호출에서는 회상을 건너뛴다.
    - 회상이 실패해도 같은 턴의 다음 모델 호출에서 다시 시도하지 않도록 저장소 연결 전에 `lastTurnKey`를 기록한다.
  - `agy-pre-invocation`은 지원 중단 예정인 `ephemeralMessage` 대신 `systemMessage`로 주입한다.
    - 컴팩션 뒤 세션 컨텍스트와 프롬프트 기억을 함께 보낼 때에는 세션 컨텍스트를 앞 스텝으로, 프롬프트 기억을 뒤 스텝으로 나눈다.
- 세션 상태 파일 경로와 폴백
  - Claude Code는 훅 stdin의 `scratchpad_dir` 아래 `mem4j-state.json`을, `agy`는 `artifactDirectoryPath` 아래 `scratch/mem4j-state.json`을 사용한다.
  - 해당 디렉터리 필드가 비어 있는 환경에서는 `~/.config/mem4j/state/<세션ID>.json`으로 폴백한다.
  - 세션 시작 시 기본 폴백 디렉터리에서 현재 세션 파일을 제외하고 7일 넘게 수정되지 않은 `.json`과 `.mem4j-state-*.tmp` 파일을 정리한다.
  - 상태 파일 쓰기는 반쯤 쓰인 JSON이 읽히지 않도록 임시 파일 작성 뒤 이름 바꾸기로 교체한다(짧은 재시도 포함).
  - Claude Code와 Codex는 컴팩션 뒤 `SessionStart`에서 상태 파일의 기존 업무 스코프를 이어받아 상시 지침을 복원한다.
- `agy` 컴팩션 뒤 복원
  - `agy`는 컨텍스트 압축 뒤에 `SessionStart`를 다시 호출하지 않는다.
  - 대신 `agy-pre-invocation`이 `transcript.jsonl`의 `CHECKPOINT` 수 증가를 감지한다.
  - 새 체크포인트가 감지되면 회상 전에 상태 파일의 `injectedKeys`를 비우고, 활성 스코프 기준으로 상시 지침과 스코프 목록을 `systemMessage`로 재주입한다.
  - 같은 턴 안에서 체크포인트가 늘어나면 `injectedKeys`를 비우고 세션 컨텍스트만 다시 주입하며, `turn.index` 증가와 회상은 건너뛴다.
  - `lastCheckpointCount`는 세션 컨텍스트 복원이 성공했을 때에만 올린다.
  - 세션 복원과 회상 가운데 한쪽만 실패하면 성공한 쪽의 결과는 그대로 주입하고 오류만 로그에 남긴다.
- 스코프 선택 방식
  - 동작 규칙은 [실행 구조 문서](../architecture/runtime.md#훅-연동과-로컬-설정)를 따른다.
  - 훅은 그래프의 `Scope` 링크를 일괄 자동 확장하지 않는다.
  - 에이전트는 첫 프롬프트와 작업 전환 시점에 필요한 업무 스코프를 선택한다.
    - `SessionStart`의 스코프 목록이나 `mem4j scope list`에서 고른다.
  - 선택한 스코프는 `mem4j instruction recall -state <상태 파일> -scope <이름>`으로 활성화한다.
  - 플랫폼 전제와 제약:
    - CLI는 세션의 작업 디렉터리를 알 수 없으므로 `config.json`을 읽지 않는다.
    - Claude Code 훅 입력의 `cwd`는 세션 중 `cd`를 따라 바뀐다.
      - `CLAUDE_PROJECT_DIR`은 세션을 띄운 디렉터리로 유지된다.
    - Codex 훅은 `cwd`를 사용하며 프롬프트마다 설정을 다시 읽는다.
- 기본 `Entity` 설정 전제
  - 동작 규칙은 [실행 구조 문서](../architecture/runtime.md#훅-연동과-로컬-설정)를 따른다.
  - 메인 세션은 `Entity`를 직접 고르지 않으므로 `SessionStart` 안내 절에 전체 `Entity` 이름 목록을 넣지 않는다.
  - 이전 상태 파일에 `addedEntities` 필드가 남아 있어도 JSON 해석 시 무시되어 세션이 정상 동작한다.
- 최근 대화 턴 반영
  - Claude Code, `agy`, Codex의 프롬프트 훅은 모두 최근 3턴을 `query` 단계와 `decision` 단계에 함께 넘긴다.
  - `agy`는 `transcript.jsonl`에서 `source`가 `USER_EXPLICIT`인 `USER_INPUT`과 `PLANNER_RESPONSE`의 `content`만 읽고 `thinking`, 도구 호출, `SYSTEM_MESSAGE`는 무시한다.
  - 트랜스크립트를 읽지 못하면 오류를 로그에 남기고 최근 턴 없이 회상을 계속한다.
- 프롬프트 실행 로그와 쿼리 병렬화
  - 프롬프트 훅은 단일 쿼리 임베딩으로 `Reminder`·`Statement`·`Event` 세 읽기 쿼리를 병렬 실행해 대기 시간을 줄인다.
  - 훅과 워커 로그는 세션 ID가 있으면 `~/.config/mem4j/logs/<세션 ID>.jsonl`에, 없으면 `~/.config/mem4j/hook.log`에 JSONL 형식으로 기록한다.
    - `agy` 훅은 `conversationId`를 파일 이름으로 사용한다.
  - 공용 `hook.log`는 5MB를 넘으면 `hook.log.1`로 교체하며, 세션별 로그 파일에는 회전과 크기 상한을 적용하지 않는다.
    - 로그 쓰기가 실패해도 훅 동작은 중단하지 않는다.
  - 이벤트, 턴 번호, 필터 통과 여부, 활성 스코프, 매칭 키 목록, 최고 유사도 점수, 소요 시간, 오류를 남겨 `threshold` 조정 근거로 사용한다.
    - 프롬프트 길이 필터 기준은 [실행 구조 문서](../architecture/runtime.md#훅-연동과-로컬-설정)를 참고한다.
- 타임아웃과 장애 허용
  - `mem4j hook`은 상시 지침과 스코프 목록을 서버에 요청할 때 10초 타임아웃을 적용한다.
    - Claude Code, `agy`, Codex의 프롬프트 훅은 `agy`의 세션 복원과 서버 회상을 합쳐 25초 상한을 적용한다.
      - 30초 훅 타임아웃 전에 알림과 회상 결과를 출력한다.
      - 훅은 남은 시간을 요청에 담고, 서버는 그보다 2초 일찍 응답한다.
    - 서버는 토큰 준비와 `query` 단계에 합쳐서 12초 타임아웃을, `decision` 단계 HTTP 요청마다 10초 타임아웃을 적용한다.
  - 설정·자격 증명·네트워크 오류가 발생해도 종료 코드 0과 빈 응답을 반환한다.
    - 원문 검색이 실패하면 로그 상태는 `error`로 기록한다.
- 상태 파일 잠금 및 중복 주입 방지
  - Claude Code에서는 병렬 도구 호출로 `PostToolUse`가 동시에 실행될 수 있다.
  - 세 하네스 모두 상태 파일 갱신은 `<상태 파일>.lock`을 `O_CREATE|O_EXCL`로 생성해 직렬화한다.
  - 잠금은 짧은 재시도와 총 대기 상한을 적용하며, 오래된 잠금 파일은 제거하고 잠금 획득에 실패하면 상태 쓰기만 건너뛴 채 주입을 계속한다.
  - 주입한 항목의 키는 유형 접두사(`reminder:`, `statement:`, `event:`)를 붙여 상태 파일에 기록하고, 이미 기록된 항목은 다시 주입하지 않는다.
  - 누적된 키는 Claude Code와 Codex에서 `source: "compact"`인 `SessionStart`에서, `agy`에서 `CHECKPOINT` 수 증가 시점에 초기화한다.
- Claude Code 알림 파일과 소비 방식
  - 알림 파일은 상태 파일과 같은 디렉터리의 `mem4j-notifications.jsonl`이며, 각 줄은 `{"ts": "<UTC RFC3339>", "text": "<알림 문구>"}` 형식이다.
  - `claude-user-prompt`는 파일을 고유한 임시 이름으로 바꾼 뒤 읽고 삭제해 기록 프로세스와의 경합을 피한다.
  - 짧은 프롬프트에서도 미전달 알림이 있으면 알림 블록만 주입한다.
  - 프롬프트 전체가 `<cross-session-message>` 또는 `<task-notification>` 블록이면 회상(`query`·`decision` 단계 포함)과 알림 전달을 건너뛴다.
    - 세션 상태 파일, 알림 파일, 보류 파일을 변경하지 않고 현재 턴 번호로 `skipped`만 기록한다.
    - 사유에는 `peer_prompt` 또는 `task_notification`을 적는다.
- 도구 호출 식별자와 턴 기록
  - `claude-post-tool-use`는 그래프를 조회하지 않고 도구 호출에서 식별자를 추출해 턴 상태에 기록한다.
  - 대상은 파일 도구의 `file_path`·`notebook_path`(상대 경로와 파일명)와 `Bash` 호출의 명령어 단어다.
  - 3자 미만 문자열과 공통 셸 명령은 제외한다.
  - `claude-stop`은 `last_assistant_message`의 단일 백틱 인라인 코드(3~200자)를 턴 식별자와 합친다.
  - 합친 턴 기록은 `~/.config/mem4j/turns/<세션ID>.jsonl`에 한 줄씩 덧붙인다.
  - 다른 `Stop` 훅이 응답을 차단해 턴이 이어지면 같은 턴 번호로 기록이 여러 줄 남을 수 있으며, 마지막 줄이 최종 응답에 해당한다.
- 프롬프트 `query` 단계와 `decision` 단계
  - 서버의 `internal/recall`이 `query` 단계 호출, 후보 수집, `decision` 단계 호출, 실패 처리를 수행한다.
    - Claude Code, `agy`, Codex 훅은 트랜스크립트에서 최근 3턴을 읽어 서버에 보내고, 결과 주입과 상태 저장을 맡는다.
    - `agy`에서 `rootConversationId`가 설정되어 있고 `conversationId`와 다르면 `subagent_prompt` 사유로 회상을 건너뛴다.
    - Codex에서 훅을 실행할 때 rollout에는 현재 턴의 `task_started`가 있고 `UserMessage`는 아직 없다.
    - `turn_trigger`가 `user` 외의 비어 있지 않은 값이거나 세션에 `parent_thread_id`가 있으면 회상을 건너뛴다.
  - 서버는 원문 의미 검색, 전체 `Entity` 이름 갱신, `query` 단계를 병렬로 시작한다.
    - `SessionStart`와 직전 프롬프트가 상태 파일의 `knownEntities`에 이름 목록을 저장해 두며, 목록이 있을 때에는 조회 완료를 기다리지 않고 `query` 단계를 즉시 시작한다.
    - 모델이 고른 `Entity` 이름은 새로 읽은 목록으로 검증한다.
    - 원문 의미 검색은 활성 스코프의 `Reminder`와 전체 `Statement`·`Event`를 찾는다.
    - `query` 단계는 ChatGPT 요금제의 Responses API로 `gpt-6.2-sol`을 추론 단계 `low`로 호출한다.
      - 비용은 캐시 토큰과 일반 입력 토큰을 분리해 뷰어의 모델별 단가표로 계산한다.
    - 입력은 전체 `Entity` 이름, 기본 `Entity`, 활성 스코프, 작업 디렉터리, 최근 3턴, 현재 프롬프트다.
    - 출력은 `{"entities":[...],"queries":[...]}`이며, 목록에 없는 이름과 기본 `Entity` 중복을 빼고 `Entity`는 최대 3개, 검색어는 최대 4개로 제한한다.
    - `query` 단계가 실패하거나 12초를 넘기면 기본 `Entity`에 연결된 기억과 원문 검색 결과만 `decision` 단계로 보낸다.
  - `query` 단계가 둘 다 빈 배열을 반환하고 기본 `Entity`도 없으면 `Statement`·`Event` 조회와 `decision` 단계를 건너뛴다.
    - 기본 `Entity`가 있으면 거기에 연결된 기억만 조회해 `decision` 단계로 보낸다.
  - 대상 `Entity`(기본 목록과 `query` 단계가 고른 목록의 합집합)마다 `Statement`와 `Event`를 조회하고, 검색어마다 전체 기억을 의미 검색한다.
    - 두 결과와 원문 검색 결과를 합친 뒤 중복과 이미 주입한 키를 제외한다.
    - 후보가 100건을 넘으면 `Entity`로 조회한 항목도 검색어(없으면 프롬프트 원문)와의 유사도를 계산해 내림차순으로 100건만 남긴다.
  - `decision` 단계는 Vertex AI Decisions API(`gemini-decision-2`)에 후보 전부를 한 번에 보낸다.
    - 엔드포인트는 `https://aiplatform.googleapis.com/v1beta1/projects/<프로젝트>/locations/global/decisions`이며 임베딩과 같은 서비스 계정 인증을 사용한다.
    - 공유 입력에는 작업 디렉터리, 최근 3턴, 현재 프롬프트를 넣고, 후보별 `noul` 질문에는 제목, `Entity`, 날짜, 본문을 넣는다.
    - 질문 키는 API 규칙(`[A-Za-z0-9_-]+`, 64자 이하)을 만족하도록 순번 키(`c0`, `c1`, ...)를 써서 원래 키로 다시 대응시킨다.
    - `noul` 점수가 `0.4` 이상인 항목만 주입하며, `Reminder`는 `decision` 단계 없이 주입한다.
    - HTTP 429나 5xx가 반환되면 0.5초 기다린 뒤 한 번만 재시도한다.
    - 재시도 뒤에도 실패하거나 안전 차단이 발생하면 원문 검색에서 점수가 높은 최대 3건만 주입한다.
    - 다만 `query` 단계가 둘 다 빈 배열을 반환해 기본 `Entity`만 판별하던 경우에는 실패 시 아무것도 주입하지 않는다.
    - 비용은 입력 100만 토큰당 \$0.10으로 계산한다.
  - 세션별 로그에 두 단계의 소요 시간, 모델, 토큰, 비용, 선택 결과, 후보와 점수, 실패 사유를 기록한다.
    - `query` 단계: `queryMs`, `queryModel`, `queryTokens`, `queryCostUsd`, `queryEntities`, `queryTerms`, `queryError`
    - `decision` 단계: `decisionMs`, `decisionModel`, `decisionTokens`, `decisionCostUsd`, `decisionCandidates`, `decisionScores`, `decisionKept`, `decisionDropped`, `decisionFallback`, `decisionError`
- 대화 기록 전송
  - `claude-stop`, `claude-session-end`, `agy-stop`, `codex-stop`은 숨김 서브커맨드 `mem4j hook conversation-upload`를 분리된 프로세스로 시작하고 바로 끝난다.
    - 답변이 트랜스크립트에 늦게 기록될 수 있으므로 이 프로세스는 2초 기다린 뒤 읽는다.
  - 세 하네스는 트랜스크립트의 끝에만 내용을 덧붙인다고 전제한다.
    - 따라서 추출 규칙이 같으면 프롬프트 수가 줄지 않는다. 줄었다면 추출에 문제가 있는 것이므로 서버가 거부한다.
    - 프롬프트 수가 줄어들 수 있게 추출 규칙을 고칠 때에는 `conversation.RulesVersion`을 올린다.
  - 세션 하나는 PC 한 대에서만 진행한다고 전제하고, 트랜스크립트를 읽기 시작한 PC 시각으로 최신 여부를 정한다.
  - 하네스별 특이 사항
    - Claude Code의 시각은 트랜스크립트 안에서 앞뒤가 바뀔 수 있으므로 시각으로 정렬하지 않는다.
    - Claude Code의 큐 주입 프롬프트에는 ID가 없어 기록된 시각을 ID로 쓴다.
    - `agy`가 알려 주는 `transcript.jsonl`은 긴 내용이 잘려 있으므로 같은 폴더의 `transcript_full.jsonl`을 읽는다. 프롬프트 ID로는 `step_index`를 쓴다.
    - `agy`의 `Stop`은 출력에 `decision`이 필요하다. `continue`가 아닌 값이면 턴이 그대로 끝난다.
  - Claude Code와 Codex에서 중단한 턴은 `Stop`이 실행되지 않을 수 있으며, 다음 턴의 전송에 포함된다.
  - 세션별 로그의 `conversation-upload` 항목에 `prompts`와 압축한 크기 `uploadBytes`를 기록한다.
    - 더 늦게 읽은 대화가 이미 저장되어 있으면 `outdated` 사유로 `skipped`를 기록한다.
- 회상 기록
  - 동작 규칙은 [실행 구조 문서](../architecture/runtime.md#회상-기록)를 따른다.
  - 훅이 받은 프롬프트 글은 앞뒤 공백을 빼면 대화에서 뽑은 프롬프트 글과 같다고 전제한다.
    - 훅 로그의 `promptHash`로 대화의 프롬프트를 찾고, 같은 글이 여러 번이면 시각이 가까운 것끼리 짝짓는다.
    - Claude Code의 스킬이나 사용자 지정 `/` 명령은 대화에 프롬프트로 남지 않으므로, 취소한 프롬프트와 똑같이 기록된다.
  - 하네스가 자른 주입문에도 첫 두 줄은 남는다고 전제한다.
    - Claude Code의 주입문은 자르기 전 글이 남는 `hook_success` 대신 `hook_additional_context`에서 읽는다.
  - 보낸 기록의 ID는 세션별 로그에서 `conversation-upload` 항목의 `sentRecallIds`에 적는다.
    - 응답을 받지 못하면 같은 기록을 두 번 보낼 수 있으므로, 로그를 읽을 때에는 `recallId`마다 하나만 쓴다.
  - Codex와 `agy`에서 마지막 턴을 중단하고 세션을 끝내면 그 턴의 `inject`는 남지 않는다.
- `config.json` 비활성화 스위치
  - `autoMemory`가 거짓이면 Claude Code, `agy`, Codex의 모든 훅과 숨김 워커가 빈 응답과 `memory_disabled` 로그만 남기고 종료한다.
  - 숨김 워커는 작업 파일에 담긴 `workDirs`로 실행 시점에 다시 확인한다.
- `agy` `SessionStart` 경고 제약
  - `agy` 훅의 `errorMessage`는 비대화형 `-p` 모드를 비정상 종료로 처리하므로 경고와 설정 오류 전달에 사용하지 않는다.
- Claude Code 정제 워커
  - 저장된 대화를 Cloud Run Job에서 정제하므로 훅은 정제 워커를 더 이상 시작하지 않으며, 아래는 남아 있는 코드의 동작이다.
  - 메인 모델 계열이 `opus` 또는 `fable`일 때에만 작업 파일(`mem4j-gather-job-<트리거>-*.json`)을 생성한다.
    - 메인 모델 ID는 트랜스크립트의 마지막 비-사이드체인 `assistant` 항목에서 우선 읽고, 없으면 상태 파일의 `model`로 폴백한다.
    - 정제 워커의 `claude -p` 분기 호출에는 버전이 붙은 ID 대신 계열 별칭(`opus` 또는 `fable`)을 넘긴다.
    - 숨김 서브커맨드 `mem4j hook claude-distill-worker <작업 파일>`을 분리된 프로세스로 시작하고 즉시 반환한다.
    - `SessionEnd` 훅은 실행 예산이 1.5초이므로 작업 파일 생성과 프로세스 시작만 수행하고 반환한다.
  - `SessionEnd` 정제 워커는 운영체제 잠금(`mem4j-gather.lock`)으로 세션당 하나만 실행한다.
    - Windows에서는 `LockFileEx`, 그 외 OS에서는 `flock`을 사용한다.
    - `PreCompact`는 잠금을 건너뛰고 병렬로 실행한다.
    - 워커는 실행 동안 잠금 파일 핸들을 열어 두고, 종료하면 운영체제가 잠금을 해제한다.
    - 잠금 획득에 실패한 `SessionEnd` 워커는 `mem4j-gather.rerun` 표시를 남기고 종료한다.
    - 워커는 패스를 마칠 때마다 재실행 예약 표시를 소비하고, 잠금 해제 직후에도 표시를 한 번 더 확인해 경합을 피한다.
  - 상태 파일의 `lastGatheredTurn`보다 큰 턴만 턴 기록 파일에서 읽어 처리하며, 같은 턴 번호는 마지막 줄을 사용한다.
    - 성공 뒤에는 처리한 가장 높은 턴 번호로 `lastGatheredTurn`을 올리되, 병렬 `PreCompact` 실행을 고려해 값을 낮추지는 않는다.
  - 분기 실행에는 별도 타임아웃을 두지 않으며 `--tools "Bash"`, `--allowedTools "Bash(mem4j *)"` 옵션을 적용한다.
    - 권한과 출력은 `--permission-mode dontAsk`와 `--output-format json`으로 지정하며 `--json-schema`는 사용하지 않는다.
    - 보고는 최종 응답 텍스트의 JSON 객체로 받으며, `changes`, `instructionProposals`, `usage` 세 필드로 구성한다.
    - `instructionProposals`는 `scopes`·`title`·`body`·`reason`을, `usage`는 `turn`·`usedKeys`를 포함한다.
    - `mem4j` 프로세스가 `changes`는 알림 파일에, `instructionProposals`는 `mem4j-pending-instructions.jsonl`에 쓴다.
    - 처리한 턴마다 `"kind": "gather"` 턴 기록을 덧붙이되, `usedKeys`는 턴별로 적고 `changes`는 해당 패스의 가장 높은 턴 기록에만 한 번 적는다.
  - `claude-session-end`는 상태 파일의 `sessionEnded`를 참으로 설정하고, `claude-session-start`는 거짓으로 초기화한다.
    - `sessionEnded`가 참인 상태로 완료된 워커는 알림 파일과 보류 파일 기록을 건너뛰고 턴 기록만 남긴다.
  - `claude-user-prompt`는 알림 파일과 같은 방식으로 보류 파일을 소비해 알림 블록에 함께 넣으며, 짧은 프롬프트에서도 전달한다.
  - 세션별 로그에 정제 실행 내역을 기록한다.
    - `claude-stop`: `turn`
    - `claude-pre-compact`, `claude-session-end`: `turn`
    - `claude-distill-worker`: `turn`, `trigger`, `queued`, `turnRange`, `changeCount`, `proposalCount`, `distillMs`, `distillModel`, `distillTokens`
    - `claude-distill-rerun`: `turn`, `status`(`set` 또는 `consumed`), `trigger`

## 워커 세션 분기

- 아래 전제는 [워커 세션 분기 실험](../experiments/worker-fork-cache.md)의 측정 결과에 근거한다.
- 워커는 `claude -p --resume <메인 세션 ID> --fork-session`으로 메인 세션을 분기해 실행한다.
  - 메인 세션과 같은 모델로 실행하면 메인 세션의 프롬프트 캐시를 읽는다.
  - 모델을 바꾸면 캐시가 무효화된다.
- 분기 세션은 원본 세션에 기록된 시스템 프롬프트 스냅숏을 그대로 사용한다.
  - `--append-system-prompt`와 `--system-prompt`는 오류 없이 무시된다.
  - `--system-prompt-snapshot off`로 스냅숏을 끄면 캐시가 무효화된다.
  - 캐시를 유지하면서 워커에 역할 지침을 주려면 분기 세션의 첫 사용자 메시지로 전달해야 한다.
- 도구 사용을 제한하는 방법에 따라 캐시 유지 여부가 다르다.
  - `--tools`로 도구를 지정하거나 `--settings`로 `PreToolUse` 훅을 추가하면 캐시가 유지된다.
  - `--disallowedTools`나 `permissions.deny`로 도구를 금지하면 캐시가 무효화된다.
  - `--json-schema`도 도구 목록을 바꿔 캐시를 무효화하므로 분기 워커에서는 사용하지 않는다.
- 분기 세션에서도 메인 세션과 같은 훅이 실행된다.
- `claude -p --output-format json`의 토큰과 비용 필드는 분기 여부에 따라 범위가 다르다.
  - 분기 호출의 `total_cost_usd`와 `modelUsage`에는 원본 세션의 누적 사용량이 포함된다.
  - 최상위 `usage` 객체의 토큰 필드만 이번 실행의 전체 API 호출 합계다.
    - `input_tokens`, `cache_read_input_tokens`, `output_tokens`와 `cache_creation` 아래 `ephemeral_5m_input_tokens`·`ephemeral_1h_input_tokens`를 읽는다.
    - 로그의 토큰 객체에는 캐시 쓰기를 `cacheCreation5m`과 `cacheCreation1h`로 나누어 기록하며, 구분 값이 없으면 `cache_creation_input_tokens`를 `cacheCreation1h`로 기록한다.
  - `usage.iterations`는 마지막 API 호출만 포함하므로 사용하지 않는다.
  - 비분기 호출(과거 `query` 단계와 판정 모델)의 `total_cost_usd`는 해당 호출의 단독 비용이다.
  - 분기 호출 로그에는 누적 비용을 빼고 최상위 `usage` 토큰만 기록하며, 비분기 호출에는 토큰과 `total_cost_usd`를 함께 기록한다.

## Sign in with ChatGPT (SIWC) 자격 증명과 토큰 갱신

- 훅 연동 규칙은 [실행 구조 문서](../architecture/runtime.md#훅-연동과-로컬-설정)를 따른다.
  - `agy`의 `SessionStart` 입력에는 시작 사유(`source`)가 없으므로 매번 로그인 상태를 확인한다.
  - 세션 시작 로그인 확인 컨텍스트는 3초로 제한한다.
    - 넘으면 훅은 확인을 포기하고 진행하며, 서버는 진행 중인 토큰 갱신을 끝까지 마친다.
    - 이 요청이 인스턴스가 0개인 서버를 미리 띄운다.
  - 훅 로그에는 토큰과 이메일을 기록하지 않는다.
- 로그인 정보는 서버가 메모리와 Secret Manager 시크릿 `mem4j-siwc`에 보관하며, 리프레시 토큰은 응답에 넣지 않는다.
  - `POST /v1/siwc/access-token`만 액세스 토큰과 만료 시각을 반환한다.
    - 서버와 따로 실행되는 정제 Job이 ChatGPT를 직접 호출할 때 쓴다.
    - 만료까지 5분 이하로 남은 토큰은 갱신한 뒤 반환한다.
    - 다른 경로와 같은 API Key를 요구한다.
  - 브라우저 승인과 코드 교환은 PC의 CLI가 하고, 서버가 단계마다 결과를 저장한다.
  - 서버 인스턴스가 최대 1개라고 전제하므로 프로세스 안의 잠금만 쓴다.
  - 시크릿을 직접 바꾸면 실행 중인 서버가 알지 못하므로, 로그인은 항상 `mem4j siwc`로 한다.
  - 호스트 ID(`urn:uuid:` + UUIDv4)는 첫 로그인 전에 생성해 저장하고, 발급받은 `client_id`와 함께 로그아웃 뒤에도 유지한다.
  - 저장하는 비밀을 줄이기 위해 ID 토큰은 저장하지 않으며 재로그인 시 `id_token_hint`도 보내지 않는다.
  - ID 토큰 서명은 검증하지 않고 발급자, 대상, 만료 시각, `nonce`만 확인한다.
    - OpenAI 서버에서 HTTPS로 토큰을 직접 받고, 계정 정보를 권한 판단에 쓰지 않기 때문이다.
  - `chatgpt.tokens.use.direct` 권한이 없으면 로그인을 실패 처리하고 토큰을 저장하지 않는다.
    - 첫 로그인이나 로그아웃 상태에서 실패하면 `client_id`와 재동의 표시를 남겨 다음 로그인에 `prompt=consent`를 붙인다.
    - 기존에 유효한 토큰이 있는 상태에서 재로그인이 실패하거나 취소되면 기존 로그인을 유지한다.
- 토큰 갱신은 잠금으로 직렬화한다.
  - 만료까지 5분 이하로 남았을 때 갱신하며, 잠금을 얻은 뒤 로그인 정보를 다시 읽어 다른 요청이 이미 갱신한 토큰을 재사용한다.
  - 갱신 요청 타임아웃은 10초이고, 잠금 대기 상한은 15초다.
  - 새 토큰을 시크릿의 새 버전으로 저장한 뒤 이전 버전을 삭제한다.
    - 저장에 실패하면 새 토큰을 메모리에서 계속 쓰면서 30초 간격으로 다시 저장하고, 오류 로그를 남긴다.
    - 다시 저장하기 전에 인스턴스가 꺼지면 다시 로그인해야 한다.
  - Cloud Run은 요청을 처리하는 동안에만 CPU를 주므로, 회상 응답을 먼저 보낸 뒤에도 갱신과 저장이 끝날 때까지 요청 처리를 마치지 않는다.
  - 갱신 요청이 시작된 뒤 호출자 컨텍스트가 끝나도 서버가 새로 발급한 리프레시 토큰을 잃지 않도록 요청을 취소하지 않고 저장한 뒤 반환한다.
  - 서버가 리프레시 토큰을 사용 불가로 거부하면 로그아웃 상태로 판정해 토큰을 지우고 `client_id`와 호스트 ID는 남긴다.
  - 네트워크 오류, 타임아웃, `5xx`, `invalid_client`는 로그인 정보를 바꾸지 않고 오류만 반환한다.
- 이어지는 호출에 같은 `session-id` 헤더를 보내야 프롬프트 캐시가 안정적으로 적용된다.
  - OpenAI 문서에는 없는 동작이며, Codex 소스와 실제 호출로 확인했다.
- 함수 호출과 프롬프트 캐시는 다음 명령으로 실제 ChatGPT에서 확인한다.
  - `config.json`에 적힌 서버에서 액세스 토큰을 받아 PC에서 호출하며, 기억은 읽거나 바꾸지 않는다.

```bash
MEM4J_LIVE=1 go test -count=1 -v -run TestLiveFunctionCalls ./cmd/mem4j
```

## 원격 정제

- `cmd/mem4j-distill-job`은 다음 전제에 따라 동작한다.
  - 정제 Job은 한 번에 하나만 실행한다.
    - 수정 도구는 기억의 본문 전체를 바꾸므로, 동시에 실행하면 한쪽의 수정이 사라질 수 있다.
    - 오케스트레이터는 실행 중인 정제 Job이 없을 때만 기록을 읽으므로, `running`으로 남은 기록을 실패로 센다.
  - 새 내용이 있는지는 시각이 아니라 대화 객체의 `generation`으로 판단한다.
    - Claude Code 세션이 끝나면 새 내용이 없어도 대화를 다시 저장하므로, 정제 Job이 모델을 호출하지 않은 성공 기록을 남긴다.
  - 오케스트레이터는 `run.json`의 본문 대신 객체 메타데이터의 `status`, `generation`, `complete`를 읽는다.
    - 메타데이터가 없는 기록은 이 값을 적기 전에 성공한 첫 실행뿐이다.
- 대화를 읽지 못한 실패는 기록하지 않으므로 연속 실패 횟수에 들어가지 않는다.

## 정제 시험

- `cmd/mem4j-distill`은 GCS에 저장된 대화를 `gpt-6.2-sol`로 정제하고, 기억을 어떻게 바꾸려 했는지 기록만 한다.
  - 기억 조회와 액세스 토큰 발급에는 배포된 서버를 쓰고, ChatGPT 구독 한도를 쓴다.
  - 저장하지 않은 변경은 조회 결과에 나타나지 않으므로, 새 기억이 `recall`로 검색되는지는 확인할 수 없다.
- 서버의 수정 규칙을 고치면 `internal/distill`의 시험용 규칙도 함께 고친다.
- 대화 파일은 버킷의 `transcripts/<하네스>/<세션 ID>.jsonl.gz`를 디렉터리 구조 그대로 내려받는다.
  - 작업 디렉터리는 객체 메타데이터의 `workDirs`에서 확인한다.
- `-from`과 `-to`로 프롬프트 범위를, `-model`과 `-effort`로 모델과 추론 강도를 바꾼다.

```bash
MEM4J_SERVER_URL="<서버 주소>" go run ./cmd/mem4j-distill \
  -conversation "transcripts/claude/<세션 ID>.jsonl.gz" -work-dir "<작업 디렉터리>" -out .refs/distill-trial
```

- 결과는 `-out` 아래의 `<하네스>/<세션 ID>/<시작 시각>/`에 저장한다.
  - `report.md`에는 모델의 보고와 실제 변경 목록이, `run.json`에는 모든 모델 호출과 도구 호출이 들어 있다.
  - 대화와 기억의 내용이 그대로 들어 있으므로 커밋하지 않는다.

## 기억 MCP 도구

- 서버의 `POST /mcp`는 MCP 세션을 유지하지 않으며, 다른 경로와 같은 API Key를 요구한다.
- 요청 본문은 4MiB로 제한한다.
- `graph_query`는 Neo4j의 읽기 모드로 실행한다. 읽기 모드는 접근 통제 수단이 아니며, 같은 API Key로 수정 도구도 호출할 수 있다.
- 로그에는 도구 이름, 걸린 시간, 성공 여부만 남긴다. Neo4j나 Vertex AI에서 난 오류는 오류 코드나 정해진 문구로 남긴다.
- `mem4j` 기억 명령은 플래그, `-file`, 세션 상태 파일만 PC에서 처리하고, 입력값은 서버가 검사한다.
  - 요청이 실패해도 다시 보내지 않는다. 생성 요청이 두 번 처리되면 같은 기억이 두 개 생길 수 있다.
- 다음 명령으로 실제 환경에서 확인한다. 임시 노드를 만들었다가 지운다.
  - `TestLiveMemoryTools`는 모든 도구와 세션 시작 조회를 테스트 안에서 실행한 서버로 확인한다.
    - 이 서버는 `~/.config/mem4j/.secrets/neo4j.txt`의 자격 증명으로 Neo4j에 접속한다.
  - `TestLiveMemoryCommands`는 `config.json`에 적힌 서버로 `mem4j` 명령을 실행한다.

```bash
MEM4J_LIVE=1 go test -count=1 -run TestLiveMemoryTools ./cmd/mem4j-server
MEM4J_LIVE=1 go test -count=1 -run TestLiveMemoryCommands ./cmd/mem4j
```

## 로컬 세션 뷰어(`mem4j view`)

- `mem4j view`는 `127.0.0.1:17474`에 로컬 HTTP 서버를 열고 URL을 출력한다.
  - URL을 출력한 직후 기본 브라우저로 연다.
  - 브라우저를 실행하지 못하면 표준 오류에 한 줄을 출력하고 서버를 계속 실행한다.
  - 종료 신호를 받을 때까지 실행한다.
- 목록에는 Claude Code, `agy`, Codex의 최근 세션을 최대 20개까지 표시한다.
  - 각 하네스가 저장한 트랜스크립트를 직접 읽는다.
  - `agy` 세션은 `~/.gemini` 아래 `antigravity`, `antigravity-cli`, `antigravity-ide`에서 읽는다.
  - `agy`는 작업 디렉터리와 부모 세션 ID를 `conversation_summaries.db`에서 읽는다.
    - SQLite를 읽기 전용으로 열고 WAL에 기록된 변경 사항도 읽는다.
  - `agy`와 Codex에서 부모 세션 ID가 있는 서브에이전트 세션은 제외한다.
  - 파일 수정 시각과 관계없이 트랜스크립트에 기록된 마지막 활동 시각의 내림차순으로 정렬한다.
  - 하네스마다 세션 ID 리본의 색을 달리하며 디렉터리별로 묶지 않는다.
  - 각 카드에 디렉터리 이름, 모델, 시작 및 마지막 활동 날짜와 시각, 프롬프트 수를 표시한다.
- Claude Code, `agy`, Codex 카드를 클릭하면 상세 화면으로 이동하고 `Sessions` 링크를 누르면 목록으로 돌아간다.
  - 여러 브라우저 탭에서 서로 다른 세션을 열 수 있다.
  - 상세 화면의 상태, SSE, 주입 본문 요청에는 세션 ID를 지정한다.
- 상세 화면에서는 트랜스크립트와 `~/.config/mem4j/logs/<세션 ID>.jsonl`의 크기를 1초마다 확인한다.
  - 새로 추가된 줄만 읽어 SSE(`/events?session=<세션 ID>`)로 브라우저에 보낸다.
  - 메인 세션 응답은 `message.id` 기준으로 중복을 제거해 한 번만 집계한다.
  - 트랜스크립트에서는 사용자가 직접 입력한 프롬프트와 큐 주입(`queue-operation` `remove`)만 프롬프트로 센다.
    - 요청 중단 표시(`[Request interrupted by user`), `<cross-session-message>` 블록, `<task-notification>` 블록은 제외한다.
    - `!`로 실행한 셸 명령의 입력(`<bash-input>`)과 출력(`<bash-stdout>`, `<bash-stderr>`)도 `UserPromptSubmit` 훅을 거치지 않으므로 제외한다.
  - 스냅숏을 만들 때 트랜스크립트 프롬프트 순번을 `claude-user-prompt` 로그의 턴 번호에 순서대로 대응시킨다.
    - `peer_prompt`와 `task_notification` 건너뜀 로그는 제외하고, 프롬프트 시각보다 1초 넘게 앞서 끝난 로그도 건너뛴다.
    - 턴 도중에 입력해 큐에 들어간 프롬프트는 `UserPromptSubmit` 훅이 큐에 넣기 전에 실행된다.
      - 따라서 정렬에는 트랜스크립트의 꺼낸 시각 대신 같은 내용의 `queue-operation` `enqueue` 시각을 쓴다.
    - 대응하는 로그가 없으면 첫 프롬프트에는 턴 번호 1을, 그 이후 프롬프트에는 직전 턴 번호에 1을 더한 값을 부여한다.
    - 대응하는 프롬프트가 없는 훅 행은 바로 앞선 프롬프트 턴에 포함하고, 첫 프롬프트 이전 행은 턴 0에 배치한다.
- 화면은 세션 헤더, 카테고리별 집계 표(`main`, `query`, `decision`, `judge`, `augment`, `distill`, 합계), 백그라운드 대 메인 비용 비율, 프롬프트별 타임라인으로 구성한다.
  - 집계 표의 `query`, `decision`, `judge`, `augment` 행은 각각 호출 기록이 있을 때에만 표시한다.
    - 실패했거나 비용이 0인 호출도 기록이 있으면 표시하며, `main`, `distill`, 합계 행은 항상 표시한다.
    - 행을 숨겨도 합계와 비용 비율 계산은 달라지지 않는다.
  - 타임라인은 최근 20개 프롬프트를 기본으로 보여 주고, 이전 프롬프트는 버튼으로 펼친다.
  - 턴마다 `main` 행은 토큰과 비용을 합쳐 한 행으로 만들고 해당 턴의 맨 위에 배치한다.
    - 비용을 계산하지 못한 응답이 하나라도 포함되면 합친 행에는 비용을 표시하지 않는다.
  - 주입 키와 중복 키가 모두 없는 `ok`나 `skipped` 상태의 `PostToolUse` 훅 행은 표시하지 않는다.
    - 표시되는 `PostToolUse` 훅 행에는 로그의 `toolName`이 있으면 도구 이름을 함께 적는다.
  - 상태가 `ok`나 `skipped`인 `Stop` 훅 행과 대화 기록 전송 행도 표시하지 않는다.
  - 사유가 `peer_prompt`나 `task_notification`인 `skipped` 상태의 `UserPromptSubmit` 훅 행도 표시하지 않는다.
  - 같은 메시지가 연속되는 `PostToolUse` 항목은 하나로 묶어 횟수와 평균 소요 시간을 표시한다.
  - 주입(`inject`) 행의 버튼으로 mem4j가 메인 세션에 실제로 주입한 본문을 펼쳐 볼 수 있다.
    - 본문은 처음 펼칠 때 `/api/inject/<ID>?session=<세션 ID>`로 불러온다.
    - `SessionStart`와 `PostToolUse`는 mem4j `hook_success` 첨부의 `stdout` JSON에서 본문을 읽는다.
    - `UserPromptSubmit`은 `hook_additional_context` 첨부에서 읽는다.
      - 같은 턴에 `skipped`가 아닌 `claude-user-prompt` 로그가 있을 때만 표시한다.
  - 과거 로그에 기록된 `PostToolUse` 주입 행과 `UserPromptSubmit`의 비동기 큐 주입 행은 `async`로 표시한다.
    - `UserPromptSubmit`의 과거 비동기 주입 행은 해당 턴의 `sync` 주입 행과 별도로 표시한다.
  - 과거 로그에 `staleAsyncRecalls`가 기록되어 있으면 해당 훅이 실행된 턴에 `hook` 배지와 `async` 모드 행을 표시하고, 메시지에 항목의 원래 턴, 질의, 키를 적는다.
    - `PostToolUse` 훅 행 자체가 숨겨지는 경우에도 오래된 비동기 결과 버림 행은 표시한다.
  - 타임라인 행의 비용은 해당 행 배지와 같은 글자색으로 표시한다.
  - `decision` 행에는 주입한 키를 모두 점수와 함께 표시하고, 버린 키는 점수가 높은 5개만 점수와 함께 표시한 뒤 나머지는 개수로 적는다.
  - 과거 판정(`judge`) 행에는 판정 모델이 버린 키와 중복으로 제외한 키를 함께 표시하며, `decision`과 과거 판정 없이 중복 키만 있으면 훅 행에 표시한다.
- `agy` 상세 화면은 `transcript.jsonl`, `transcript_full.jsonl`, 훅 로그를 함께 읽는다.
  - `source`가 `USER_EXPLICIT`인 `USER_INPUT`만 프롬프트로 센다.
  - 훅 로그에는 턴 번호가 없으므로 훅 행과 주입 본문은 시각이 같거나 앞선 마지막 프롬프트가 속한 턴에 배치한다.
  - `agy-pre-invocation`의 `duplicate_turn` 건너뜀 행은 숨기고, `query`와 `decision` 필드가 있으면 배지와 집계를 Codex와 같은 방식으로 표시한다.
  - `query`와 `decision` 필드가 없는 과거 `agy-pre-invocation` 로그는 매칭 없이 끝난 정상 실행에 `no match`를 붙이고, 매칭 키가 있으면 최고 점수, 유형별 건수(`R/S/E`), 키 목록을 표시한다.
  - 주입 본문은 mem4j 헤더로 시작하는 `SYSTEM_SDK` `SYSTEM_MESSAGE`에서 읽는다.
    - `transcript.jsonl`은 본문을 잘라 기록하므로 `transcript_full.jsonl`의 전문을 우선 사용한다.
    - 컴팩트한 뒤 다시 주입한 세션 지침은 `SessionStart` 주입 행으로 따로 표시한다.
  - `CHECKPOINT`는 토큰을 집계하지 않는 `compaction checkpoint` 훅 행으로 표시한다.
- Codex 상세 화면은 `~/.codex/sessions/**/rollout-*-<세션 ID>.jsonl`과 훅 로그를 함께 읽는다.
  - 파일 첫 줄이 같은 ID의 `session_meta`이고 `parent_thread_id`가 비어 있을 때만 연다.
    - `guardian` 같은 서브에이전트 세션이 쓴 토큰은 부모 세션 비용에 합산하지 않는다([#17](https://github.com/nil-park/mem4j/issues/17)).
  - 프롬프트는 `event_msg`/`item_completed`의 `UserMessage`로 세며, 목록의 프롬프트 수도 같은 규칙을 따른다.
    - 직전 `task_started`의 `turn_trigger`가 `user`이거나 비어 있는(0.177 미만) 턴의 메시지만 센다.
    - 턴 도중에 추가한 메시지(steering)도 프롬프트로 센다.
    - `queue` 턴은 피어 메시지로 보고 제외한다([#18](https://github.com/nil-park/mem4j/issues/18)).
  - 턴의 첫 프롬프트에는 `task_started` 시각을 쓰고, steering 메시지에는 각자의 시각을 쓴다.
    - Codex는 처음 시작할 때와 재개할 때 모두 턴 안에서 `SessionStart` 주입을 `UserMessage`보다 먼저 기록한다.
    - 따라서 첫 `SessionStart` 주입도 `agy`처럼 `Prompt #1`에 배치한다([#19](https://github.com/nil-park/mem4j/issues/19)).
  - `SessionStart` 훅 행과 주입 본문은 `agy`와 같은 시각 기준으로 턴에 배치한다.
    - 훅 로그 시각은 초 단위로 절삭되므로 `ok` 상태의 `codex-session-start` 로그를 주입 메시지와 순서대로 짝짓는다.
    - 짝지은 훅 행에는 주입 메시지의 밀리초 시각을 부여해 두 행을 항상 같은 턴에 배치한다.
  - 주입 본문은 mem4j 헤더로 시작하는 `developer` 메시지의 `input_text` 블록에서 읽고, `payload.id`를 주입 ID로 쓴다.
  - `UserPromptSubmit` 훅 행은 훅 로그의 프롬프트 순번에 따라 배치한다.
    - 주입 본문은 해당 `UserMessage` 뒤에 기록한 `developer` 메시지에서 읽는다.
  - 토큰은 `token_usage_record`를 `response_id` 기준으로 중복을 제거해 집계한다.
    - 입력 토큰에서 캐시 읽기와 캐시 쓰기를 뺀 값을 비캐시 입력으로 표시한다.
    - `output_tokens`에 추론 토큰이 이미 포함되어 있으므로 따로 더하지 않는다.
    - `model`이 없는 0.177 미만 기록은 직전 `turn_context.model`로 단가를 찾는다.
  - 최상위 `compacted`는 토큰을 집계하지 않는 `compaction checkpoint` 훅 행으로 표시한다.
    - 같은 지점의 `ContextCompaction` 항목과 `compacted` 안의 토큰 기록은 읽지 않는다.
- 비용은 모델별 API 단가표로 추산하며, `query`는 `queryCostUsd`를, `decision`은 `decisionCostUsd`를, 과거 `judge`와 `augment`는 각각 `judgeCostUsd`와 `augmentCostUsd`를 그대로 사용한다.
  - 과거 `claude-rewrite-worker` 로그와 `rewrite*` 필드도 `augment` 카테고리로 계속 읽고 `augment` 배지로 표시한다.
    - 이 과거 행에는 100K 초과 `haiku` 단가 추산을 유지한다.
  - 과거 로그의 `cacheCreation` 단일 필드는 1시간 단가로 계산한다.
  - `agy`가 기록한 `gemini-4-neon`과 `gemini-helium` 응답은 Gemini API 입력, 캐시 읽기, 출력 단가로 추산한다.
  - Codex가 기록한 `gpt-6.2-sol`, `gpt-6.3-astra`, `gpt-6.1-terra`, `gpt-6-luna` 응답은 OpenAI API 단가로 추산한다.
    - 입력이 272K 토큰을 넘는 요청에는 입력, 캐시 읽기, 출력 전체에 장문 컨텍스트 단가를 적용한다.
  - 단가표에 없는 모델은 토큰 수만 표시하고 비용은 출력하지 않는다.

## 훅 스모크 테스트

- `mem4j hook` 각 서브커맨드에 샘플 stdin JSON을 파이프로 넘겨 출력 JSON 형식을 확인한다.
  - 짧은 입력(`"응"`, `"ping"`)에서 임베딩 호출 없이 빈 응답이 나오는지 확인한다.
  - `agy-pre-invocation`에 같은 `conversationId`와 `lastUserInput`을 두 번 연속 넘겨 두 번째 호출이 건너뛰어지는지 확인한다.
- 실제 Claude Code와 `agy` 세션에서 `SessionStart` 주입 내용이 프롬프트 인젝션 경고 없이 정상 수용되는지 확인한다.
