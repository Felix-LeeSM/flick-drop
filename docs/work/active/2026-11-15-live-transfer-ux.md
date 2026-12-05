---
type: Work Note
title: 2026-11-15 Live Transfer UX Decisions
description: UX and copy decisions for Live transfer, Note, Enter Code modal, and Request note flows.
tags: [work-note, ux, live-relay]
status: draft
---

# 2026-11-15 Live transfer · Note · Enter Code UX 결정 기록

Flick의 `Send with code` → `Live transfer` 개편 논의에서 확정한 UX·문구 결정과 미확정 열린 질문을 기록한다. 다국어 용어집 초안([2026-11-12-i18n-glossary.md](./2026-11-12-i18n-glossary.md))의 영어 원문 정리와 후속 번역 작업의 선행 기준 문서다.

## Goal

1. 첫 화면(`CreateSecretPage.svelte`), 헤더(`SiteHeader.svelte`), 대기 화면(`PipeWaitingPanel.svelte` / `PipePendingList.svelte`), 코드 수신(`ReceiveCodeModal.svelte` → `OpenSecretPage.svelte`)의 영어 UX·문구를 확정한다.
2. 확정안을 프로토타입(`web/src/routes/prototype/send-with-code/`)으로 최종 검증한 뒤, 별도 이슈/브랜치(`docs/architecture/agent-workflow.md`)로 실제 프로덕션 코드와 `2026-11-12-i18n-glossary.md`에 반영한다.

## Scope

- 검증용 모킹 프로토타입(untracked, `.git/info/exclude` 등록): `web/src/routes/prototype/send-with-code/` (`http://localhost:5173/prototype/send-with-code`)
- 프로덕션 반영 대상(현재 미수정):
  - `web/src/lib/components/SecretTypeSelector.svelte`
  - `web/src/lib/components/CreateSecretPage.svelte`
  - `web/src/lib/components/SiteHeader.svelte`
  - `web/src/lib/components/PipeWaitingPanel.svelte`
  - `web/src/lib/components/PipePendingList.svelte`
  - `web/src/lib/components/ReceiveCodeModal.svelte`
  - `web/src/lib/components/OpenSecretPage.svelte`
  - (`Live transfer` 확인 필수 고정 범위 선택 시) `web/src/lib/state/pipe-relay.svelte.ts`, `internal/piperelay/coordinator.go`, `internal/httpapi/piperelay.go`, `docs/architecture/security-model.md`, `internal/piperelay/AGENTS.md`
  - (`Request` 메모 포함 시) `web/src/lib/components/CreateRequestPage.svelte`, `web/src/lib/components/SubmitRequestPage.svelte`, `docs/architecture/request-links.md`

## Decisions (확정 완료)

### 1. 비밀 유형 1번 이름 및 아이콘 (`I2`)
- **결정:** 첫 번째 비밀 유형 탭을 `Text`(`TypeIcon`)에서 **`Note`(`FileTextIcon`)**로 바꾼다.
- **반영 지점:** `web/src/lib/components/SecretTypeSelector.svelte:options` 첫 항목(`{ type: 'text', label: 'Note', icon: FileTextIcon }`).
- **연관 문구:** `CreateRequestPage.svelte`의 안내 문구 `"Get a link for someone to send you text, a file, or credentials, once."` 등에서 유형을 가리키는 `text`도 `a note` 등으로 함께 정합성을 맞춘다.

### 2. 전달 방식 탭·제목·실행 버튼 (`N4`)
- **결정:** 2번째 전달 방식 탭 이름만 `'Send with code'`에서 **`'Live transfer'`**로 바꾼다.
- **유지 항목:** `CreateSecretPage.svelte`의 페이지 제목(`<h1>Send a secret</h1>`)과 실행 버튼 라벨(`Start live transfer`)은 현재 프로덕션 그대로 유지한다.

### 3. 작성 폼 구조 및 3자리 확인 항상 필수 (스위치 제거)
- **결정:** 작성 폼의 기본 입력 구성은 유지하되, **`Require confirmation before transfer` 스위치를 제거하고 모든 `Live transfer` 세션에서 3자리 확인 대기실(`W4 + P2`)을 항상 필수**로 고정한다.
- **세부 구성 (`CreateSecretPage.svelte`):**
  - `Live transfer` 탭 부제: `Received a 6-digit code? Enter it here` (클릭 시 수신 모달 오픈).
  - `Create link` 탭 부제: `Need one from someone else? Request a secret`.
  - `Note` 탭 입력칸 라벨(`Message`) 및 플레이스홀더(`Paste text`) 유지.
  - 기존 선택 스위치 `Require confirmation before transfer` (`SwitchRow`)와 `How confirmation works` 팝오버는 제거한다. (초기 논의의 스위치 유지안 `F0` + `C0/C1`에서, 다중 접속 대기실 `W4 + P2`를 기본 흐름으로 채택함에 따라 선착순 탈취 차단·단일 흐름 일관성을 위해 확인 필수로 최종 전환.)

### 4. 헤더 진입 및 수신 흐름 (`R4` + `Enter Code`, 코드 전용 모달)
- **결정:**
  1. 헤더 버튼(`SiteHeader.svelte:showEnterCode`) 라벨을 **`Enter Code`**로 바꾼다 (기존 `<span class="sr-only">Enter </span>Code` 제거).
  2. `Enter Code` 클릭 시 **6자리 코드 전용 모달(`Enter transfer code`)**만 연다 — `Secret link` 입력 탭은 모달 안에 함께 두지 않는다.
  3. **6자리 코드 입력(`Enter transfer code`)**과 **3자리 확인 번호 대기(`Read this to the sender` · 3자리 숫자)**까지는 모달 안에서 진행한다.
  4. 보낸 사람이 `Send`를 눌러 복호화·전송이 완료되면 모달이 닫히고 **`OpenSecretPage.svelte` 레이아웃의 전체 `Secret` 페이지로 이동**하여 결과(`Note`, `CredentialView`, 파일 다운로드 카드)를 표시한다. (기존 `ReceiveCodeModal.svelte`처럼 작은 모달 안에 시크릿을 띄우거나 바깥 클릭으로 증발하는 문제를 해소한다.)

### 5. 대기 화면 레이아웃 및 문구 톤 (`W4`)
- **결정:** 단일 컴팩트 히어로 카드(`W4`)와 평문 톤 캡션을 사용한다.
- **작성 폼(`CreateSecretPage.svelte`) 하단 캡션:** `never stored on the server` (기존 `fixed 3-minute in-memory relay · 0B storage` 대체).
- **대기 화면(`PipeWaitingPanel.svelte`) 구성:**
  - 상단 바: `● LIVE TRANSFER CODE` · `Expires in MM:SS`
  - 코드 안내: `Recipient clicks Enter Code in the header and enters:` + 6자리 코드 박스
  - 액션 영역: `[Copy code]` | `[Show QR]` 2열 버튼 아래 중앙 고스트 버튼 `Cancel live transfer` 배치
  - 하단 풀폭 안내 배너(`<aside>`): `Keep this tab open. Nothing is saved on the server — your browser sends the secret live when the recipient connects.` (`Cancel` 버튼을 배너 내부에 우겨넣지 않고 액션 영역으로 분리)
  - 기존 상시 `StageSteps` 박스, 풀폭 2단 버튼, 하단 긴 `aside` 안내 블록은 제거한다.

### 6. 3자리 수신자 확인 영역 (`P2`)
- **결정:** `W4` 카드 내부의 `PipePendingList`에서 접속 후 긴 안내 문장(`Ask your receiver to read their number, then send to that row. The other devices get nothing.`)을 제거하고 제목과 행만 남긴다.
- **세부 구성:**
  - 배지: `{pending.length} of {capacity} devices waiting`
  - 제목(`<h3>`): `Which number does your receiver see?`
  - 접속 0대일 때만 짧은 안내: `Waiting for receiver to enter the code…`
  - 접속 1대 이상일 때는 부제 없이 연결 목록 행(3자리 번호 · `Connection N` · 기기/경과 시간 · 거절 `X` · `Send`)만 표시한다.
  - 행 컨트롤 크기·톤: 3자리 번호(`VerifyDigits size="sm"`, 32px) 높이에 맞춰 거절 `X`는 고스트 `icon-sm`(32×32px, hover 시 `destructive` 틴트)으로, `Send`는 `size="sm"`(높이 32px)으로 두고 세로 터치 영역(44px)은 확장 히트 영역(`::after`)으로 확보한다.
  - 모바일(`480px` 미만) 행 레이아웃: 상단에 `Connection N` + 기기/경과 시간, 하단에 `[3자리] · [X] · [Send]`를 배치해 기기명이 말줄임되지 않게 한다.

### 7. `Request` 요청 메모 라벨 (`Q3`)
- **결정:** `Request` 흐름(`CreateRequestPage.svelte`, `SubmitRequestPage.svelte`)에 요청 메모를 둘 경우 라벨을 **`Note`**(`Q3`)로 사용한다.
- **세부 구성:**
  - 요청 생성 폼(`/request`): 선택 입력칸 라벨 `Note` (`Optional`), 안내 문구 `Shown to the person opening your request link.`
  - 상대 제출 화면(`/r/{id}`): 상단 안내 배너 라벨 `Note from requester` + 요청자 메모 내용 표시.

## Open Questions (구현 전 범위·기술 확인)

1. **`Request` 요청 메모(`Q3`) 포함 범위 및 저장 경계 (`CreateRequestPage.svelte`, `SubmitRequestPage.svelte`)**
   - **포함 여부:** `Note`(`Q3`) 라벨은 확정했으며, 이번 `Live transfer` UX 개편에 함께 넣을지 별도 이슈로 분리할지 결정 필요.
   - **저장 경계:** 포함 시 URL `#fragment`(`docs/architecture/request-links.md`: `/r/{id}#submit=<token>&fp=<fingerprint>`)에 실어 서버 0B 비저장을 유지할지, 서버 메타데이터에 저장할지 결정 필요.
2. **구현 착수 전 세부 동작·백엔드 정리 범위 확인**
   - **확인 항상 필수 이식 범위:** 프론트엔드 `CreateSecretPage.svelte`에서 스위치를 제거하고 항상 `requireConfirmation = true`로 시작할 때, `web/src/lib/state/pipe-relay.svelte.ts` 및 백엔드 `internal/piperelay/coordinator.go`·`internal/httpapi/piperelay.go`·관련 테스트(`CreateForms.browser.mjs`, `LiveRelay.browser.mjs`, `piperelay_test.go`, `coordinator_test.go`)의 `RequireConfirmation = false` 분기도 함께 제거할지, 구버전 클라이언트 호환을 위해 서버 분기는 남길지 결정 필요.
   - **QR/해시 진입(`/#code=305817`):** QR 스캔 시 `SiteHeader.svelte`가 `Enter Code` 모달을 자동 오픈해 동일하게 3자리 확인 후 `Secret` 전체 페이지로 이동시킬지.
   - **`Secret` 전체 페이지 라우트/히스토리 모델:** 코드 수신 완료 후 `OpenSecretPage` 레이아웃을 `/receive` 같은 별도 URL 경로로 둘지, 홈(`/`) 상태 전환으로 처리할지 (새로고침 시 메모리 전용 비밀 유실 방지·안내 포함).
   - **`W4` 완료(`Transfer complete`) / 실패(`Transfer failed`) 상태 및 프로덕션 이식 점검:** `390px` 모바일 `P2` 2줄 행·여백·`Cancel live transfer` 배치는 프로토타입(`ProtoPendingList.svelte`, `ProtoWaitingPanel.svelte`)에서 검증 완료했으며, 프로덕션 `PipePendingList.svelte` 이식 시 동일한 축소 버튼(`32px` 고스트 `X` + `sm` `Send`) 및 `480px` 미만 줄바꿈 반영 여부와 `W4` 완료/실패 문구 최종 점검 필요.
3. **다국어 용어집 후속 확정 ([2026-11-12-i18n-glossary.md](./2026-11-12-i18n-glossary.md))**
   - 위 항목 확정 후 용어집의 영어 기준어를 `Note` · `Live transfer` · `Enter Code`로 갱신하고, 기존 `Open Questions` 6건(`passphrase`·`burn`·`secret`·한국어 문체·일본어 `Expires after`·`key`) 및 신규 영문 용어의 한·일 대역어를 확정한다.

## Checks

- 2026-11-15: 확정안(`I2`, `N4`, `F0`, `R4 + Enter Code` 코드 전용, `W4 + P2` 확인 항상 필수 고정, `Q3`) 반영 프로토타입(`web/src/routes/prototype/send-with-code/`) 검증:
  - **Tailwind v4 누락 유틸리티·여백/높이·버튼 보정 (`ProtoWaitingPanel.svelte`, `ProtoPendingList.svelte`, `ProtoReceiveView.svelte`, `ProtoRequestView.svelte`):** `.git/info/exclude` 대상 경로에서 누락됐던 padding/gap 및 `S4` 제출 입력칸 `#proto-req-submit-note` 최소 높이(`min-h-40` → `10rem`, `160px`)를 `<style>`로 명시하고, `Cancel live transfer` 분리 배치 및 `32px` 고스트 `X`·`Send` 정렬을 적용함.
  - **`Enter Code` 코드 전용 모달 & `Q3` 반영:** `ProtoReceiveView.svelte`에서 `6-digit code` | `Secret link` 탭과 `1b. Link input`을 제거하고(링크 열람은 `ManageSecret`의 `Open link as recipient`에서 전체 페이지 `Ready to open`으로 직행), `ProtoRequestView.svelte`와 `types.ts`에 `Q3`(`Note` / `Note from requester`)를 고정함.
  - **수신자 확인 항상 필수 고정 (`+page.svelte`, `ProtoWaitingPanel.svelte`, `ProtoReceiveView.svelte`, `mock-server.svelte.ts`, `types.ts`, `README.md`):** `SwitchRow#proto-require-confirmation` 및 `confirmDefault` (`C0`/`C1`) 선택 축을 제거해 모든 `Live transfer`가 `W4 + P2` 3자리 대조 대기실을 거치도록 고정함(`Create link` 모드의 Passphrase 스위치는 유지, `proto-switcher`는 `stage` `S1`–`S4` 축만 유지).
  - **`pnpm --dir web check`:** `web/src/routes/prototype/send-with-code/` 내 `.svelte`/`.ts` 진단 `0`건 (`svelte-check` 전체 `376 errors and 6 warnings in 9 files`에는 미수정 `proto-switcher.js` 및 타 파일 JS `checkJs` 경고만 포함).
  - **Playwright Chromium 검증 (`1280x800` 데스크톱, `390x844` 모바일):**
    - `S1` (`switcherAxes: ["stage"]`, `Require confirmation before transfer` 스위치 제거로 `switchCountOnS1Code: 0`, `Create link` 스위치 `1`) → `Start live transfer` → `S2` (`0 of 10 devices waiting` → 자동 참가 1행) → `S3` (`Enter Code` → `Connect with code` → `Read this to the sender` → `Approve` → `Secret` 페이지) → `S4` 전체 E2E 흐름 확인.
    - `cssIssues: []`, 데스크톱 스크린샷 시각 검수, `S1`/`S2` 모바일 가로 오버플로 `0px`, 콘솔 에러 `0`건, `/prototype/send-with-code` 응답 `HTTP 200`.
- 2026-11-16: `S3` 수신 거절(`declined`) 모달 화면 개편 및 부분 코드 입력 버그 수정 (`types.ts`, `ProtoReceiveView.svelte`):
  - **거절 상태 전용 화면(`mockStep = 'declined'`):** `verify` 단계의 `Connected · Code ...`, `Read this to the sender`, 3자리 숫자 박스, 붉은 테두리 알림 박스를 모두 걷어내고 전용 상태(`.proto-declined-card`: 48px 원형 `X` 배지, `Code XXX-XXX · Declined` micro 캡션, Instrument Serif `26px` 제목 `The sender declined this connection`, 안내 문구, `44px` 전체 너비 outline `Close` 버튼) 및 `2b. Declined` 시뮬레이터 알약을 추가함.
  - **`normalizePipeCode` `<6`자리 예외 수정 (`ProtoReceiveView.svelte`):** 부분 입력 및 초기화 상태에서 `normalizePipeCode`가 던지던 `Code must be a 6-digit number` 오류를 `cleanPartialPipeDigits` / `resolveSixDigitCode` 분기로 해소함.
  - **검증:** `pnpm --dir web check`에서 `send-with-code/` 내 `.svelte`/`.ts` 진단 `0`건(전체 `svelte-check` 출력은 미수정 `proto-switcher.js` 및 타 파일 진단 포함), Playwright(`1280×800`) `Connect with code` → `Decline connection` → `Close` 복귀 및 스크린샷 검수, 콘솔 에러 `0`건, `/prototype/send-with-code` 응답 `HTTP 200`.
- 2026-11-16: 실제 양방향 크로스탭 E2E 사용 검증, 실사용 버그·권한 혼선 수정 및 시연 영상 제작 (`+page.svelte`, `mock-server.svelte.ts`, `ProtoWaitingPanel.svelte`, `ProtoReceiveView.svelte`):
  - **발견·수정한 문제 6건:**
    1. 수신 모달 내 가짜 발신자 제어 UI 제거(`ProtoReceiveView.svelte`, `ProtoWaitingPanel.svelte`, `mock-server.svelte.ts`): `verify` 단계에서 발신자 전용 권한인 `Approve` / `Decline connection`을 노출하던 `mock sender action` 박스를 제거하고 실제 수신자 전용 self-disconnect 동작인 `Not my transfer — disconnect` (`disconnectLiveReceiver`, `pending.length === 0` 시 발신 대기 복귀)만 남김.
    2. 오입력 암호 경고 사라짐(`ProtoReceiveView.svelte`): `attemptUnlockLinkSecret` 실패 후 `$effect`가 `resolvedLinkSecret` 변경을 감지해 `linkPassphraseInput`과 `linkUnlockError`를 즉시 지우던 문제를 `lastSealedContext` 키 비교로 수정해 `Incorrect passphrase. 4 attempts remaining.` 경고가 유지되도록 함.
    3. 6자리 코드 덮어쓰기 막힘(`ProtoReceiveView.svelte`): 초기값(`305-817`)이 채워진 상태에서 `Digit 1`을 클릭해 새 숫자를 칠 때 `maxlength="1"` 때문에 새 숫자 입력이 무시되던 문제를 `maxlength="2"` + 포커스 시 전체 선택 + `setDigitAt` 마지막 숫자 반영으로 수정하고, 알약 라벨을 `Fill sample code`로 정정함.
    4. 거절 후 재접속 번호 중복(`mock-server.svelte.ts`): `denyLiveReceiver`로 `pending`이 비워진 뒤 다음 수신자가 다시 `Connection 1`로 보이던 번호 산식을 `deniedConnectionIds.length`를 포함해 `Connection 2`부터 증가하도록 수정.
    5. 2탭 실사용 충돌 및 대기 상태 미동기(`+page.svelte`, `ProtoWaitingPanel.svelte`, `mock-server.svelte.ts`): `Start live transfer` 직후 850ms 가짜 자동 참가 타이머를 제거해 2번째 탭이 첫 접속(`Connection 1`)으로 정상 연결되게 하고, `Waiting (0 joined)` 버튼이 `mockServer.clearLivePending`을 통해 `localStorage`까지 초기화하도록 수정 (`mock server` 바의 `Device 482 joined` / `+ Simulate device joining`은 유지).
    6. 거절 모달 닫힘 깜빡임(`+page.svelte`): `Close` 클릭 직후 모달 페이드아웃 애니메이션(150ms) 동안 `mockReceiveStep`이 즉시 `'code'`로 바뀌어 `Enter transfer code`가 잠깐 비치던 문제를 닫힘 완료 후 다음 진입 시 초기화하도록 수정.
  - **최종 E2E 검증 & 시연 영상 (`live-transfer-walkthrough.mp4`):**
    - Playwright Chromium 양방향 2탭 E2E 13단계 + `Not my transfer — disconnect` 복귀(`hasDeclineBtn: 0`, `hasApproveBtn: 0`) 통과, 콘솔·페이지 에러 `0`건.
    - 산출 영상: [live-transfer-walkthrough.mp4](file:///Users/felix/Desktop/study/burn-links/web/src/routes/prototype/send-with-code/live-transfer-walkthrough.mp4) (`1440×900`, H.264 `yuv420p`, `30fps`, `52.50s`, `read_file`로 전 구간 프레임 직접 검수 완료).
