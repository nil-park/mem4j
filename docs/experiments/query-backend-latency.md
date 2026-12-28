# mem4j `query` 경로별 응답 시간 측정

- `query` 단계를 직접 SIWC 호출과 세 하네스 CLI로 실행했을 때의 응답 시간과 입력 토큰을 비교했다.
- 2026-12-24에 Windows 11 PC 한 대에서 측정했다.
- 사용한 CLI 버전은 Claude Code 2.1.357, Codex CLI 0.180.0, Antigravity CLI 1.6.3이다.

## 측정 대상 모델

- 모든 경로에서 추론 단계(effort)는 `low`로 설정했다.

| 경로           | 모델 지정값         | 실제 모델                                        |
| -------------- | ------------------- | ------------------------------------------------ |
| 직접 SIWC 호출 | `gpt-6.2-sol`       | `gpt-6.2-sol`                                    |
| `codex exec`   | `gpt-6.2-sol`       | `gpt-6.2-sol`                                    |
| `claude -p`    | `sonnet`(별칭)      | `claude-sonnet-5-6` (`modelUsage` 출력으로 확인) |
| `agy`          | `gemini-helium-low` | Gemini Helium, Low (CLI가 세부 버전을 미표시)    |

## 측정 방법

- 모든 경로에 같은 입력(엔티티 이름 30개, 최근 대화 3턴, 한국어 질문 1개)을 전달했다.
- `siwc`, `codex`, `claude`, `agy` 순서로 5라운드 교대 실행했다.
- 직접 SIWC 호출은 훅 프로세스 실행과 맞추기 위해 호출마다 새 `http.Transport`로 연결을 새로 열었다.
- 호출 시작부터 응답 파싱 완료까지 걸린 시간을 쟀으며, 토큰 갱신 시간은 포함하지 않았다.
- 커밋 `5df8732`에서 아래 명령으로 재현할 수 있다.

```bash
MEM4J_LIVE=1 go test -v -run TestLiveQueryBackendLatency ./cmd/mem4j
```

## 결과

| 경로           | 중앙값 | 최솟값 | 최댓값 | 입력 토큰(캐시 포함) |
| -------------- | ------ | ------ | ------ | -------------------- |
| 직접 SIWC 호출 | 2.843s | 2.727s | 3.819s | 574                  |
| `codex exec`   | 3.878s | 3.556s | 3.996s | 5,331                |
| `claude -p`    | 1.502s | 1.350s | 1.634s | 불완전 (아래 참고)   |
| `agy`          | 5.670s | 5.131s | 6.107s | 947                  |

- `claude -p`는 1회차 로그에서 캐시 쓰기 토큰이 빠졌다(`in=2`, `cache_read=0`, `cache_write=0`).
  - 2~5회차에는 매번 `in=2`, `cache_read=1,488`(합계 1,490)으로 기록되었다.
- `codex exec`는 매 회차 총 입력 토큰이 5,331이었으며, 캐시 적중 비율만 회차마다 달랐다.
- 직접 SIWC 호출은 매 회차 `in=574`, `cache_read=0`이었고, `agy`는 매 회차 `in=947`, `cache_read=0`이었다.

## 함께 관찰한 동작

- 실제 토큰 갱신 1회는 1.0초 걸렸다.
- 직접 SIWC 호출에서 `gpt-6.2-sol`에 effort `none`을 지정하면 HTTP `400`(`unsupported_value`)으로 거부된다.

## 해석

- 직접 SIWC 호출은 `agy`보다 약 2.8초, `codex exec`보다 약 1.0초 빠르며 `claude -p`보다 약 1.3초 느리다.
- `sonnet` 별칭은 나중에 더 새로운 모델로 바뀔 수 있으므로, `claude -p` 측정치는 `claude-sonnet-5-6` 기준이다.

## 측정 한계

- 경로당 5회, 단일 입력, 한 시간대에서만 측정했다.
- 응답 품질은 비교하지 않았다.
