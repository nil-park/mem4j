# mem4j

여러 에이전트 세션이 공유하는 기억을 Neo4j 그래프에 저장하고 회상·정제하는 Go CLI다.

## 주요 기능

- 지침 계열(`Scope`, `Instruction`, `Reminder`)과 백데이터 계열(`Entity`, `Statement`, `Event`)을 그래프에 저장한다.
- 활성 스코프 교집합 기준으로 상시 지침을 조립하고, 임베딩 유사도로 리마인더와 사실·이력을 회상한다.
- Claude Code, `agy`, Codex 훅에 연동해 세션 시작과 프롬프트마다 관련 기억을 자동으로 주입한다.
- 정제 워커가 백그라운드에서 대화를 분석해 기억을 갱신한다.
- 턴이 끝날 때마다 대화와 도구 입출력을 서버로 보내 GCS에 보관한다.
- 로컬 웹 뷰어(`mem4j view`)로 세션 트랜스크립트와 훅·워커 실행 로그를 함께 확인한다.

## 설치

`go install`로 바이너리를 설치한다.

```bash
go install github.com/nil-park/mem4j/cmd/mem4j@latest
```

리포지토리 루트에서 로컬 소스를 `~/.local/bin`에 직접 빌드해 설치할 수도 있다.

```bash
make install
```

설치 뒤에는 `mem4j --help`로 명령과 플래그를 확인한다.

- Neo4j 기본 자격 증명 경로는 `~/.config/mem4j/.secrets/neo4j.txt`다.
- 임베딩 호출에 쓰는 GCP 기본 자격 증명 경로는 `~/.config/mem4j/.secrets/gcp.json`이다.
- 프롬프트 회상은 Cloud Run에서 실행하는 `mem4j` 서버가 처리한다. 서버 주소와 API Key 설정은 [runbook](docs/runbook/mem4j.md#cli-기본-설정과-도움말)을 따른다.
- 훅 기본 설정과 디렉터리별 매핑은 `~/.config/mem4j/config.json`에서 읽는다.

### 훅 연동

- Claude Code와 `agy` 훅 연동은 [claude-workflow-kit](https://github.com/nil-park/claude-workflow-kit)의 `user-tools-bootstrap` 플러그인으로 설정한다.
- 플러그인의 `bootstrap-mem4j` 스킬이 훅 등록, 설정 파일 작성, `CLAUDE.md` 지침 블록 추가를 함께 처리한다.
- Codex에서는 [세션 시작, 프롬프트 제출, 턴 종료 시점의 훅](docs/runbook/mem4j.md#codex-훅-등록)을 등록한다.
- `agy`에서 대화를 서버에 보관하려면 [`Stop` 훅](docs/runbook/mem4j.md#agy-대화-전송-훅-등록)을 추가한다.

## 문서

### 아키텍처

- [docs/architecture/key-ideas.md](docs/architecture/key-ideas.md): 백그라운드 워커와 훅 주입 중심의 최상위 설계 아이디어
- [docs/architecture/memory-graph.md](docs/architecture/memory-graph.md): Neo4j 그래프 스키마와 기억 구성
- [docs/architecture/runtime.md](docs/architecture/runtime.md): 조회, 훅 연동, 백그라운드 워커 실행 구조

### 개발·운영·설정

- [docs/development/mem4j.md](docs/development/mem4j.md): 개발 전제, 플랫폼 제약, 로컬 웹 뷰어
- [docs/runbook/mem4j.md](docs/runbook/mem4j.md): CLI와 Aura 콘솔 조회 절차, 훅 동작 확인
- [docs/setup/neo4j-aura.md](docs/setup/neo4j-aura.md): Neo4j AuraDB Free 인스턴스와 MCP 연결 설정
- [docs/setup/agent-docs.md](docs/setup/agent-docs.md): Claude Code, agy, Codex 공식 문서와 원문 조회 방법
- [docs/setup/required-tools.md](docs/setup/required-tools.md): 리포지토리 작업에 필요한 CLI 도구 목록

### 결정 기록

- [docs/decisions/0001-distill-server.md](docs/decisions/0001-distill-server.md): 회상과 정제를 원격 서버로 옮기는 결정

### 실험 기록

- [docs/experiments/prompt-hook-source.md](docs/experiments/prompt-hook-source.md): 프롬프트 훅 입력 출처 확인
- [docs/experiments/query-backend-latency.md](docs/experiments/query-backend-latency.md): `query` 경로별 응답 시간과 입력 토큰 비교
- [docs/experiments/worker-fork-cache.md](docs/experiments/worker-fork-cache.md): 워커 세션 분기와 프롬프트 캐시 재사용 측정
