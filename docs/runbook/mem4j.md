# mem4j 런북

`mem4j` CLI와 Neo4j Aura 콘솔에서 스코프, 지침, 리마인더, 백데이터를 조회하고 탐색하는 절차를 정리한다.

## CLI 기본 설정과 도움말

- 상시 지침 조회, 프롬프트 회상, 기억 명령, `mem4j siwc`는 `mem4j` 서버를 거친다.
  - `~/.config/mem4j/config.json`의 `default.serverUrl`에 서버 주소를 적고, `~/.config/mem4j/.secrets/api-key.txt`에 서버 API Key를 저장한다.
  - 기억을 수정하는 명령이 `the change may have been saved`라는 오류로 끝나면, 이미 저장됐을 수 있으므로 먼저 조회한 뒤 다시 실행한다.
- 명령 목록과 플래그는 `--help`나 `help` 서브커맨드로 확인한다.

```bash
mem4j --help
mem4j reminder recall --help
```

## CLI로 스코프와 지침 조회

### 전체 스코프 목록과 연관 스코프

```bash
mem4j scope list
mem4j scope neighbors -name "듀오 세션" -depth 1
```

### 스코프 조합에 적용되는 상시 지침

- 여러 스코프에 함께 연결된 `Instruction`을 조회하려면 해당 스코프를 모두 `-scope`로 지정한다.
- 세션 도중 활성 스코프를 누적하려면 `SessionStart`가 알려 준 세션 상태 파일 경로를 `-state`로 함께 넘긴다.

```bash
mem4j instruction recall -scope "<사용자>" -scope "듀오 세션"
mem4j instruction recall -state "<세션 상태 파일 경로>" -scope "코드 작성"
```

### 프롬프트 기반 리마인더 조회

- 활성 스코프 교집합 안에서 프롬프트와 코사인 유사도가 기본 임계값(`0.75`) 이상인 `Reminder`를 조회한다.

```bash
mem4j reminder recall -scope "<사용자>" -scope "GitHub 리포지토리" -query "변경 사항을 커밋하고 PR 올려줘"
```

### 특정 스코프에 연결된 모든 상시 지침

- 다른 스코프와의 결합 여부와 무관하게 특정 스코프에 연결된 `Instruction`을 모두 조회한다.

```bash
mem4j graph query -cypher "MATCH (i:Instruction)-[:APPLIES_IN]->(:Scope {name: '듀오 세션'}) RETURN i.key AS key, i.title AS title, [(i)-[:APPLIES_IN]->(t:Scope) | t.name] AS scopes, i.body AS body ORDER BY i.key"
```

## CLI로 백데이터 조회와 탐색

### 엔티티 목록, 의미 검색, 이웃 탐색

```bash
mem4j entity list
mem4j entity recall -query "루꼴라 앱"
mem4j entity neighbors -name "~/.config/mem4j/.secrets/gcp.json" -depth 2
```

### 사실(`Statement`)과 이력(`Event`) 조회

- 특정 `Entity`에 1-hop으로 연결된 항목을 바로 나열하거나, `-query`로 의미 검색을 수행한다.

```bash
mem4j statement list -entity "Recallar 안드로이드 앱"
mem4j statement recall -query "안드로이드 앱에서 토픽 편집할 수 있어?"
mem4j event list -entity "Recallar 안드로이드 앱"
mem4j event recall -query "앱 이름 변경"
```

### 기억 하나를 조회하고 본문 고치기

- `Statement`, `Event`, `Reminder`, `Instruction`은 `get`으로 하나씩 조회한다.
- `get -file`은 본문만 파일에 그대로 저장한다.
  - 파일을 고친 뒤 `edit -file`로 넘기면 본문 전체를 그 내용으로 바꾼다.

```bash
mem4j statement get -key abc2345678
mem4j statement get -key abc2345678 -file body.md
mem4j statement edit -key abc2345678 -file body.md
```

## Sign in with ChatGPT (`mem4j siwc`)

- 토큰은 서버가 Secret Manager에 저장하며 PC에는 남기지 않는다.

```bash
mem4j siwc login
mem4j siwc status
mem4j siwc ping
mem4j siwc logout
```

- `login`은 브라우저를 열어 승인을 받고 토큰을 서버에 저장한 뒤, 사용하지 않을 때의 로그인 유지 기한(30일)을 출력한다.
  - 브라우저를 자동으로 열지 못하면 터미널에 로그인 URL을 출력한다.
- `status`는 서버에 저장된 로그인 여부, 이메일, 로그인 유지 기한, 자동 갱신되는 액세스 토큰 만료 시각, 요금제 권한 여부를 출력한다.
  - 사용하지 않을 때의 로그인 유지 기한(리프레시 토큰 저장 후 30일)이 지났을 때만 `expired`로 표시한다.
- `ping`은 필요하면 토큰을 갱신한 뒤 `gpt-6.2-sol`에 짧은 요청을 보내 성공 여부, 모델, 소요 시간을 출력한다.
  - 토큰을 갱신했으면 갱신 소요 시간을 따로 출력한다.
  - 구독 한도를 조금 쓴다.
- `logout`은 OpenAI에 리프레시 토큰 폐기를 요청한 뒤 저장된 액세스 토큰과 리프레시 토큰을 지운다.
  - 폐기를 확인하지 못해도 저장된 토큰은 지우며, ChatGPT 설정에서 앱 연결을 끊으라는 안내를 출력한다.

- 로그아웃 상태이거나 요금제 권한이 없으면 훅이 경고를 보낸다.
  - 기억은 프롬프트만으로 계속 찾지만 덜 정확하다는 내용과 `mem4j siwc login` 안내를 함께 보여 준다.
  - Claude Code와 Codex는 세션 시작과 프롬프트 제출 시 화면 경고 메시지로 표시한다.
  - `agy`는 세션 시작과 프롬프트 제출 시 에이전트가 이번 답변에서 한 줄로 알린다.

## 서버 이미지 배포

- Cloud Run 서비스와 Artifact Registry 저장소, 시크릿은 별도 비공개 리포지토리의 Terraform으로 관리한다.
- 이미지는 커밋 해시를 태그로 붙여 리포지토리 루트에서 빌드한 뒤 저장소에 올린다.

```bash
docker build --platform linux/amd64 --provenance=false -f cmd/mem4j-server/Dockerfile -t "<이미지 저장소>/server:$(git rev-parse --short HEAD)" .
docker push "<이미지 저장소>/server:$(git rev-parse --short HEAD)"
gcloud run deploy mem4j --region=<리전> --image="<이미지 저장소>/server:$(git rev-parse --short HEAD)"
```

- `gcloud run deploy`에는 이미지 외의 설정 플래그를 붙이지 않는다.
  - 나머지 설정은 Terraform이 관리하므로 다음 `apply`에서 되돌아간다.
- 서버와 CLI는 같은 커밋에서 빌드해 함께 바꾼다.
- 대화 기록을 저장할 버킷 이름은 Cloud Run 환경 변수 `MEM4J_BUCKET`으로 전달한다.
  - 값이 없으면 서버가 시작되지 않으므로, 이미지를 배포하기 전에 Terraform으로 설정한다.
- 회상 기록을 암호화할 키는 32바이트 무작위 값을 base64로 적어 시크릿에 등록하고, `/secrets/log-key/log-key.txt`에 마운트한다.
  - 키가 없거나 형식이 맞지 않으면 서버가 시작되지 않으므로, 이미지를 배포하기 전에 마운트한다.
  - 키를 바꾸면 이전에 남긴 회상 기록의 본문을 읽을 수 없다.

```bash
openssl rand -base64 32 | gcloud secrets versions add <시크릿 이름> --data-file=-
```

- 회상 기록은 Cloud Logging에서 세션 ID로 찾는다.

```bash
gcloud logging read 'resource.labels.service_name="mem4j" AND jsonPayload.sessionId="<세션 ID>" AND jsonPayload.message=("query" OR "decision" OR "inject")' --freshness=7d
```

## 웹 뷰어 이미지 배포

- Cloud Run 서비스 `mem4j-web`도 별도 비공개 리포지토리의 Terraform으로 관리한다.
  - 앱에 로그인 기능이 없으므로 IAP를 켠 서비스에만 배포한다.
  - 서버와 같은 `MEM4J_BUCKET`을 설정하고, 같은 경로에 회상 기록의 암호화 키를 마운트한다.
- 화면 왼쪽 메뉴 아래에 이미지를 빌드한 커밋이 표시된다.

```bash
docker build --platform linux/amd64 --provenance=false -f cmd/mem4j-web/Dockerfile --build-arg COMMIT="$(git rev-parse --short HEAD)" -t "<이미지 저장소>/web:$(git rev-parse --short HEAD)" .
docker push "<이미지 저장소>/web:$(git rev-parse --short HEAD)"
gcloud run deploy mem4j-web --region=<리전> --image="<이미지 저장소>/web:$(git rev-parse --short HEAD)"
```

## 정제 Job 배포와 실행

- 저장된 대화는 이미지 하나를 함께 쓰는 Cloud Run Job 두 개로 정제한다.
  - `mem4j-distill`: 대화 하나에서 새로 추가된 내용을 정제해 기억을 실제로 고친다.
  - `mem4j-orchestrate`: 새 내용이 있는 대화를 찾아 `mem4j-distill`을 하나씩 실행한다.
    - Cloud Scheduler가 30분마다 실행한다.
- 두 Job도 별도 비공개 리포지토리의 Terraform으로 관리하고, 이미지는 서버와 같은 커밋에서 빌드한다.
  - 두 Job에 `MEM4J_SERVER_URL`과 `MEM4J_BUCKET`을 설정하고, 서버와 같은 경로에 API Key를 마운트한다.
  - `mem4j-orchestrate`의 `MEM4J_DISTILL_JOB`에는 `projects/<프로젝트>/locations/<리전>/jobs/mem4j-distill`을 설정한다.
  - 두 Job 모두 Cloud Run의 재시도 횟수를 0으로 설정한다.

```bash
docker build --platform linux/amd64 --provenance=false -f cmd/mem4j-distill-job/Dockerfile -t "<이미지 저장소>/distill-job:$(git rev-parse --short HEAD)" .
docker push "<이미지 저장소>/distill-job:$(git rev-parse --short HEAD)"
gcloud run jobs update mem4j-distill --region=<리전> --image="<이미지 저장소>/distill-job:$(git rev-parse --short HEAD)"
gcloud run jobs update mem4j-orchestrate --region=<리전> --image="<이미지 저장소>/distill-job:$(git rev-parse --short HEAD)"
```

### 자동 정제 시작

- 자동 정제를 처음 켜기 전에 기준점을 기록한다.
  - 한 번도 정제에 성공하지 않은 대화는 지금까지의 내용을 건너뛰고, 그 뒤에 추가된 내용부터 정제한다.

```bash
gcloud run jobs execute mem4j-orchestrate --region=<리전> --args=baseline --wait
gcloud run jobs execute mem4j-orchestrate --region=<리전> --wait
```

- 수동 실행 결과를 확인한 뒤, Terraform에서 예약 작업의 `paused`를 `false`로 바꾸고 `apply`한다.

### 자동 정제 중지

- Terraform에서 예약 작업의 `paused`를 `true`로 바꾸고 `apply`한다.
  - 급하면 아래 명령으로 먼저 멈추고 Terraform을 고친다.
  - Terraform을 고치지 않으면 다음 `apply`에서 자동 정제가 다시 켜진다.
- 새 실행을 멈춘 뒤, 실행 중인 `mem4j-orchestrate`와 `mem4j-distill`을 차례로 취소한다.

```bash
gcloud scheduler jobs pause mem4j-orchestrate --location=<리전>
gcloud run jobs executions list --job=<Job 이름> --region=<리전>
gcloud run jobs executions cancel <실행 이름> --region=<리전>
```

### 정제에 계속 실패하는 대화

- 같은 대화가 연속 3번 실패하면 자동으로 다시 정제하지 않는다.
- 원인을 고친 뒤 `mem4j-distill`을 직접 실행해 성공하면 자동 정제가 다시 시작된다.
  - 다른 `mem4j-distill`이 실행 중일 때에는 끝난 뒤에 실행한다.

```bash
gcloud run jobs execute mem4j-distill --region=<리전> --args="distill,-harness=codex,-session=<세션 ID>"
```

- 마지막으로 성공한 지점의 다음부터 처리하며, 새 내용이 없으면 모델을 호출하지 않는다.
  - 이미 정제한 내용이 바뀌어 시작 지점을 찾지 못하면, 오류를 확인하고 `-from-item=<항목 번호>`로 지정한다.

### 정제 결과 확인

- 결과는 버킷의 `distill/<하네스>/<세션 ID>/<시작 시각>/`에 있는 `report.md`와 `run.json`에서 확인한다.
  - `report.md`에 "확인 필요"로 표시된 변경은 실제로 저장됐는지 직접 조회한다.
  - 잘못된 변경은 `run.json`의 변경 전 내용(`before`)을 보고 되돌린다.

## PC에서 관리하는 파일

`mem4j`를 설치한 PC에서는 다음 파일을 관리한다.

| 경로                                                               | 내용                                                          | 관리 방법                                                        |
| ------------------------------------------------------------------ | ------------------------------------------------------------- | ---------------------------------------------------------------- |
| `~/.local/bin/mem4j.exe`                                           | 실행 파일                                                     | `make install`로 교체한다.                                       |
| `~/.config/mem4j/config.json`                                      | 서버 주소, 기본값과 디렉터리별 스코프, `Entity`, 훅 사용 여부 | 직접 고친다.                                                     |
| `~/.config/mem4j/.secrets/api-key.txt`                             | 서버 API Key                                                  | 직접 저장하며, 없으면 서버를 거치는 명령과 훅이 동작하지 않는다. |
| `~/.config/mem4j/.secrets/neo4j.txt`                               | Neo4j 자격 증명                                               | 실제 DB에 연결하는 개발용 테스트를 실행할 때만 저장한다.         |
| `~/.config/mem4j/state/<세션 ID>.json`                             | Codex 세션의 활성 스코프와 이미 주입한 기억                   | 7일 넘게 수정되지 않으면 세션을 시작할 때 자동으로 지워진다.     |
| `~/.config/mem4j/logs/<세션 ID>.jsonl`                             | 세션별 훅 로그와 주입 기록의 전송 여부                        | 30일 넘게 수정되지 않으면 세션을 시작할 때 자동으로 지워진다.    |
| `~/.config/mem4j/hook.log`, `hook.log.1`                           | 세션 ID가 없는 훅 실행 기록                                   | 5MB를 넘으면 `hook.log.1`로 교체되며, 지워도 된다.               |
| `~/.claude/settings.json`                                          | Claude Code 훅 등록                                           | [Claude Code 훅 등록](#claude-code-훅-등록)을 따른다.            |
| `~/.gemini/config/hooks.json`                                      | `agy` 훅 등록                                                 | [`agy` 훅 등록](#agy-훅-등록)을 따른다.                          |
| `~/.codex/hooks.json`                                              | Codex 훅 등록                                                 | [Codex 훅 등록](#codex-훅-등록)을 따른다.                        |
| `~/.claude/CLAUDE.md`, `~/.gemini/GEMINI.md`, `~/.codex/AGENTS.md` | `mem4j` 상시 지침 블록                                        | 세 파일의 블록을 같은 내용으로 직접 고친다.                      |

- Claude Code와 `agy`의 세션 상태 파일은 각 도구의 세션 임시 디렉터리에 있다.
- 진행 중인 세션의 로그를 지우면 아직 보내지 않은 주입 기록이 웹 뷰어에 표시되지 않는다.

## Claude Code 훅 등록

`~/.claude/settings.json`의 `hooks`에 다음 훅을 추가한다.

```json
{
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "\"$HOME/.local/bin/mem4j.exe\" hook claude-session-start"
          }
        ]
      }
    ],
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "\"$HOME/.local/bin/mem4j.exe\" hook claude-user-prompt"
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "\"$HOME/.local/bin/mem4j.exe\" hook claude-stop"
          }
        ]
      }
    ],
    "SessionEnd": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "\"$HOME/.local/bin/mem4j.exe\" hook claude-session-end"
          }
        ]
      }
    ]
  }
}
```

## `agy` 훅 등록

`~/.gemini/config/hooks.json`에 다음 `mem4j` 항목을 추가한다.

```json
{
  "mem4j": {
    "SessionStart": [
      {
        "type": "command",
        "command": "%USERPROFILE%\\.local\\bin\\mem4j.exe hook agy-session-start"
      }
    ],
    "PreInvocation": [
      {
        "type": "command",
        "command": "%USERPROFILE%\\.local\\bin\\mem4j.exe hook agy-pre-invocation"
      }
    ],
    "Stop": [
      {
        "type": "command",
        "command": "%USERPROFILE%\\.local\\bin\\mem4j.exe hook agy-stop"
      }
    ]
  }
}
```

## Codex 훅 등록

`mem4j`를 설치한 뒤 Codex 사용자 설정 디렉터리의 `hooks.json`에 다음 훅을 등록한다. 기본 경로는 `~/.codex/hooks.json`이다.
이미 등록한 훅이 있다면 `hooks.SessionStart`, `hooks.UserPromptSubmit`, `hooks.Stop` 배열에 아래 항목을 추가한다.

```json
{
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "mem4j hook codex-session-start",
            "timeout": 15,
            "additionalContextLimit": 5000
          }
        ]
      }
    ],
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "mem4j hook codex-user-prompt",
            "timeout": 30,
            "additionalContextLimit": 10000
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "mem4j hook codex-stop",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

Codex CLI의 `/hooks`에서 명령을 검토하고 신뢰한 뒤 새 세션을 연다. Codex가 `PATH`에서 `mem4j`를 찾지 못하면 `command`에 실행 파일의 절대 경로를 지정한다. [Codex 훅 문서](https://learn.chatgpt.com/docs/hooks.md)

## 훅 동작 확인과 로그 점검

- 훅은 `~/.config/mem4j/config.json`에서 기본 설정과 디렉터리별 `scopes`, `entities` 매핑을 읽는다.
  - 특정 디렉터리에서 기본 스코프를 빼려면 이름 앞에 `-`를 붙인다.
  - `entities`는 Claude Code, `agy`, Codex 모두에서 항상 후보에 포함하는 기본 목록이다.
  - 세부 규칙은 [실행 구조 문서](../architecture/runtime.md#훅-연동과-로컬-설정)를 따른다.

```json
{
  "default": {
    "serverUrl": "https://mem4j.example.com",
    "scopes": ["<사용자>", "<계정>@<호스트>"]
  },
  "C:/Git/mem4j": {
    "scopes": ["mem4j 리포지토리", "GitHub 리포지토리"]
  },
  "C:/Git/other-domain": {
    "scopes": ["-<사용자>"],
    "entities": ["other-domain"]
  }
}
```

- 샘플 JSON을 stdin으로 넘겨 각 훅의 출력을 직접 확인할 수 있다.

```bash
echo '{"cwd":"C:/Git/mem4j","source":"startup"}' | mem4j hook claude-session-start
echo '{"cwd":"C:/Git/mem4j","prompt":"응"}' | mem4j hook claude-user-prompt
echo '{"workspacePaths":["C:/Git/mem4j"]}' | mem4j hook agy-session-start
echo '{"conversationId":"smoke-1","workspacePaths":["C:/Git/mem4j"],"lastUserInput":"변경 사항 커밋하고 PR 올려줘"}' | mem4j hook agy-pre-invocation
echo '{"session_id":"codex-smoke","cwd":"C:/Git/mem4j","source":"startup"}' | mem4j hook codex-session-start
echo '{"session_id":"codex-smoke","cwd":"C:/Git/mem4j","prompt":"관련 기억을 찾아줘"}' | mem4j hook codex-user-prompt
```

- 훅의 실행 이력은 세션별 파일 `~/.config/mem4j/logs/<세션 ID>.jsonl`에 JSONL 형식으로 누적된다.
  - 세션 ID를 알기 전에 발생한 오류는 공용 `~/.config/mem4j/hook.log`에 남는다.

```bash
tail -n 20 "$(ls -t ~/.config/mem4j/logs/*.jsonl | head -n 1)"
tail -n 20 ~/.config/mem4j/hook.log
```

## Neo4j Aura 콘솔에서 조회

- Aura 콘솔 `Queries` 탭의 Saved Cypher 업로드 기능으로 [aura-queries.csv](aura-queries.csv)를 올려 사용한다.
- 업로드하면 `mem4j` 폴더 아래에 아래 여덟 쿼리가 등록된다.
  - `전체 스코프 노드 보기`: 등록된 모든 `Scope` 노드를 이름순으로 조회한다.
  - `듀오 세션 지침 표로 보기`: 특정 스코프에 연결된 `Instruction`을 표로 출력한다.
  - `듀오 세션 지침 그래프로 보기`: 특정 스코프에 직접 연결된 `Instruction`만 그래프로 표시한다.
  - `듀오 세션 지침과 전체 스코프 그래프로 보기`: 특정 스코프의 `Instruction`에 연결된 다른 `Scope`까지 함께 그린다.
  - `스코프 조합 적용 지침 보기`: `mem4j instruction recall`과 같은 교집합 조건으로 추린다.
  - `전체 리마인더 표로 보기`: 등록된 모든 `Reminder`와 연결 스코프를 표로 출력한다.
  - `전체 엔티티와 연결 그래프로 보기`: 모든 `Entity` 노드와 `Entity` 간 관계를 그래프로 표시한다.
  - `엔티티의 사실과 이력 표로 보기`: 특정 `Entity`에 1-hop으로 연결된 `Statement`와 `Event`를 표로 출력한다.
