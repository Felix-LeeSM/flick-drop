# Flick

[English](README.md) | **한국어** | [日本語](README.ja.md)

Flick은 민감한 정보와 파일을 한 번만 열리는 링크로 안전하게 전달하는 오픈 소스 셀프호스팅 서비스입니다. 업로드 전에 브라우저나 CLI에서 내용을 암호화하며, 수신자가 한 번 열거나 유효 기간이 지나면 서버에서 데이터를 삭제합니다.

**라이브 데모:** https://flick.makana.cc/ · **사용 및 개발 안내:** https://flick.makana.cc/guides/

## 주요 기능

- **1회용 암호화 링크:** 텍스트 메모, 파일(여러 파일이나 폴더는 단일 아카이브로 압축), 구조화된 템플릿(로그인, 카드, 개인 정보, 직접 입력)을 5분에서 7일 사이의 만료 시간으로 전달합니다.
- **선택적 비밀번호 보호:** 비밀번호를 설정하지 않으면 복호화 키가 URL 프래그먼트(`#key=...`)에만 담겨 서버로 전송되지 않습니다. 비밀번호를 설정하면 링크와 비밀번호가 모두 필요하며, 5회 실패하면 서버에서 해당 항목을 삭제합니다.
- **실시간 전송:** 6자리 코드와 3자리 확인 번호를 사용해 두 기기 간에 텍스트나 파일을 직접 전송합니다. 암호문은 API 메모리를 거쳐 스트리밍되며 데이터베이스나 오브젝트 스토리지에는 기록되지 않습니다.
- **비밀 요청 링크:** 상대에게 공유할 제출 링크와 본인만 보관할 수신 링크를 함께 발급합니다. 상대가 처음 제출한 내용만 한 번 열어볼 수 있으며, 상세 동작은 [요청 링크 명세](docs/architecture/request-links.md)에 정리되어 있습니다.
- **계정 없는 관리 링크:** 로그인 없이 열람 여부를 확인하거나 열람 전에 전송을 취소할 수 있습니다. 관리 링크는 전달 항목이 만료되면 함께 무효화되며, 내용을 복호화하거나 분실한 수신자 링크를 복구하는 데에는 사용할 수 없습니다. Flick은 전송 이력을 남기지 않으므로 필요한 링크는 직접 보관해야 합니다.
- **유연한 저장소와 비동기 정리:** 작은 암호화 데이터는 PostgreSQL에 인라인으로 저장하고, 큰 파일은 S3 호환 오브젝트 스토리지에 저장합니다. OCI와 Cloudflare R2 등 이름을 붙인 여러 스토리지 백엔드를 백엔드별 용량 상한과 함께 병렬 운영할 수 있으며, 열람 완료되거나 만료된 항목은 비동기 워커가 정리합니다.
- **다국어 웹 UI:** 영어, 한국어, 일본어를 지원합니다.

## 보안 모델

```text
The server should never know the plaintext secret, passphrase, or derived key.
```

- **클라이언트 암호화:** 브라우저와 CLI는 전달마다 `ML-KEM-768`과 `X25519`를 결합한 하이브리드 키를 새로 생성해 [age](https://age-encryption.org/) 형식으로 암호화합니다. 대용량 파일은 64 KiB 청크 단위로 암호화하며 마지막 청크까지 무결성 검증이 끝나기 전에는 내용을 표시하지 않습니다.
- **키 처리:** 비밀번호를 쓰지 않으면 키가 URL 프래그먼트(`#key=AGE-SECRET-KEY-PQ-1…`)로만 전달되어 HTTP 요청과 접속 로그에 남지 않습니다. 비밀번호를 설정하면 age의 `scrypt` 모드(work factor 18)로 키를 감싸고, 별도의 접근 증명(`PBKDF2-SHA-256`, 600,000회 반복)을 유도해 서버에는 그 해시만 저장합니다. 내장 생성기는 80비트 비밀번호를 생성합니다.
- **실시간 전송:** 수신 측 브라우저가 일회용 키 쌍을 생성해 공개 키만 전송하고, 송신 측이 해당 공개 키로 암호화합니다. 서버는 암호문을 메모리에서 중계만 합니다.
- **웹 암호화의 한계:** 브라우저 환경에서는 서버가 제공하는 JavaScript 코드를 신뢰해야 합니다. 클라이언트 암호화는 데이터베이스·로그·백업 유출을 방어하지만, 악의적인 운영자로부터는 보호하지 못합니다. `SHA256SUMS`로 검증한 명령줄 클라이언트를 사용하면 서버가 배포하는 코드에 대한 신뢰 의존성을 제거할 수 있습니다.

Flick은 임시 전달 도구이며 비밀번호 관리자나 장기 보관함이 아닙니다. 전체 위협 모델과 포맷은 [security-model.md](docs/architecture/security-model.md)와 [age-format-v1.md](contracts/age-format-v1.md)에서 확인할 수 있습니다.

## 명령줄 클라이언트 (`flick`)

`flick`은 브라우저와 동일한 클라이언트 암호화 방식으로 터미널에서 항목을 보내고 여는 CLI 도구입니다.

### 설치

macOS, Linux, Windows용 사전 빌드 바이너리가 각 `cli/v*` [릴리스](https://github.com/Felix-LeeSM/flick-drop/releases)에 `SHA256SUMS` 파일과 함께 제공됩니다. 실행 전에 반드시 체크섬을 검증하십시오.

**macOS / Linux:**

```bash
version=v0.4.0
platform=darwin_arm64   # 또는 darwin_amd64, linux_amd64, linux_arm64
base=https://github.com/Felix-LeeSM/flick-drop/releases/download/cli/$version

curl -fsSLO "$base/flick_${version}_${platform}.tar.gz"
curl -fsSLO "$base/SHA256SUMS"
shasum -a 256 --ignore-missing -c SHA256SUMS   # Linux에서는 sha256sum -c

tar -xzf "flick_${version}_${platform}.tar.gz"
sudo install -m 0755 flick /usr/local/bin/flick
flick version
```

**Windows:** 같은 릴리스에서 `flick_<version>_windows_amd64.tar.gz`와 `SHA256SUMS`를 내려받은 뒤 `Get-FileHash flick_<version>_windows_amd64.tar.gz -Algorithm SHA256`으로 검증하고, 압축을 풀어 `flick.exe`를 `PATH` 경로에 배치합니다.

**소스에서 빌드 (Go 1.26 이상):**

```bash
go install github.com/Felix-LeeSM/flick-drop/cmd/flick@latest
```

> `cli/v*` 태그는 Go 모듈 버전이 아닙니다. 특정 버전을 고정해야 한다면 릴리스 페이지에 기재된 커밋 해시로 설치하십시오.

### 사용법

```bash
# 사용할 Flick 인스턴스 지정 (아래는 데모 주소이며, 셀프호스팅 시 본인 도메인으로 변경)
export FLICK_SERVER=flick.makana.cc   # 스킴을 생략하면 https://로 접속

# 비밀번호 없이 전송 (키가 #key=...에 포함됨)
flick send "sk-live-example"
kubectl get secret db -o jsonpath='{.data.password}' | base64 -d | flick send
printf '%s' "$TOKEN" | flick send   # 파이프 텍스트는 바이트 그대로 전송(echo는 개행 문자 추가)

# 비밀번호 보호 또는 파일 전송
flick send -passphrase -ttl 24h "the database password"
flick send -generate-passphrase "the database password"   # 80비트 비밀번호를 만들어 stderr에 출력해요
flick send -file ./credentials.json -ttl 30m

# 구조화 자격 증명(웹의 로그인/카드/신원/사용자 정의 폼)을 JSON으로 전송
flick send -credential login.json

# 대화형 입력으로 전송
flick send

# 열기 및 소비: 페이로드는 0600 파일에 저장되고 경로만 출력됨
flick open 'https://flick.makana.cc/s/abc123#key=...'
# 페이로드 본문 직접 출력(텍스트는 바이트 그대로, 자격 증명은 label: value 형식)
flick open -reveal https://flick.makana.cc/s/abc123 > recovered.txt

# 상대에게 1회용 비밀 요청: 공유용 제출 링크와 개인 보관용 수신 링크를 함께 출력
# (수신 링크에만 복호화 키가 포함됨)
flick request -ttl 24h -note "스테이징 비밀번호 요청"
flick submit 'https://flick.makana.cc/r/abc#submit=...&fp=...' "here it is"
flick receive - < retrieval-link.txt

# 근거리 기기로 실시간 전송: 서버 저장 없이 수신자가 소리 내어 읽는 3자리 번호로 확인
# (에이전트 자동화: -confirm auto 또는 -confirm <nnn>)
flick send -live "wifi password"
# 수신자는 출력된 https://.../#code=305817 링크를 브라우저로 열거나 터미널에서 실행
flick open 'https://flick.makana.cc/#code=305817'   # 또는 flick open 305817
```

플래그는 인자 앞뒤 어디에나 배치할 수 있습니다. 명령행 인자는 `ps`와 셸 히스토리에 남으므로 비밀번호는 플래그로 받지 않으며, 스크립트에서는 입력 프롬프트 대신 `FLICK_PASSPHRASE` 환경 변수를 사용합니다.

복호화된 값은 `-reveal`을 명시하지 않으면 stdout으로 출력되지 않아 터미널 스크롤백이나 에이전트·CI 로그에 남지 않습니다. 기본 동작에서는 `0600` 권한의 파일에 저장한 뒤 경로만 출력하며, `flick open -json`도 `-reveal`을 함께 쓰지 않으면 비밀 필드 값을 제외한 구조만 출력합니다.

## 직접 운영하기

Flick은 관리형 데이터베이스 없이 소규모 Kubernetes 클러스터나 OCI Always Free 리소스에서 운영할 수 있도록 설계되었습니다. OCI 할당량과 Always Free 정책은 변경될 수 있으므로 본인 테넌시의 현재 한도를 확인해야 합니다.

- **필수 구성:** `flick-web`(빌드된 SvelteKit 앱을 서빙하는 nginx), `flick-api`(Go HTTP API), `flick-worker`(Go 정리 워커), `nats`(NATS JetStream), PostgreSQL 17(`flick_api`, `flick_worker` 데이터베이스).
- **선택 구성:** Valkey(실시간 전송 기능에 필수), S3 호환 오브젝트 스토리지(미사용 시 파일 업로드는 데이터베이스 인라인 한도인 1 MiB로 제한).
- **컨테이너 이미지:** `docker.io/haradwaith/flick-api`, `flick-worker`, `flick-web`으로 배포되며 버전 또는 커밋 태그만 제공합니다(`latest` 태그 없음).
- **HTTPS 필수:** Flick은 반드시 HTTPS로 서비스해야 합니다. `localhost` 외의 환경에서 `http://`로 접속하면 웹 앱은 모든 화면 대신 "https:// 주소로 열어 주세요." 안내만 표시하며, `flick` CLI는 해당 서버와 링크를 거부합니다.
- **매니페스트 및 설정:** Kubernetes 매니페스트는 [`deploy/base`](deploy/base)에 있습니다. [k3s 런북](docs/runbook/k3s-base.md) 또는 [OCI Always Free 런북](docs/runbook/oci-free-tier.md)을 참고하고, 전체 환경 변수는 [`.env.example`](.env.example)과 [env-contract.md](docs/architecture/env-contract.md)에서 확인합니다.

## 저장소 경계

이 저장소는 공개 저장소이며 소스 코드, Dockerfile, 범용 Kubernetes 매니페스트, 예시 환경 파일, 문서만 포함합니다. 자격 증명, kubeconfig, 개인 키, 관리자 토큰, 운영 도메인(위 데모 주소 제외), 실제 버킷 이름, 데이터베이스·PVC·백업 덤프는 비공개 운영 저장소나 로컬 오버레이에 보관해야 합니다.

## 로컬 개발

도구 버전은 `mise`로 고정합니다.

```sh
mise install
mise trust
direnv allow
```

`.env.example`을 복사해 `.env.local`을 만든 뒤(`.envrc`가 자동 로드, 실제 자격 증명은 커밋 금지) 개발 스택을 실행합니다.

```sh
mise run dev
```

주요 검증 명령:

```sh
mise run check       # 로컬 CI 진입점
mise run smoke-nats  # NATS 스모크 테스트
mise run images      # 로컬 컨테이너 이미지 빌드
mise run manifests   # Kubernetes 매니페스트 검증
mise run smoke-k3d   # 로컬 k3d 배포 스모크 테스트 (선택)
```

> Docker, k3d, kubectl, Node 등 로컬 도구가 설치되지 않은 항목은 실패 대신 `skipped`를 출력합니다. 전체 통과로 판단하기 전에 출력에 `skipped`가 있는지 확인하십시오.

## 문서 (영문)

**아키텍처**
- [Service topology](docs/architecture/service-topology.md) · [Security model](docs/architecture/security-model.md) · [Storage model](docs/architecture/storage-model.md) · [Database schema](docs/architecture/database-schema.md)
- [Event contract](docs/architecture/event-contract.md) · [Request-link contract](docs/architecture/request-links.md) · [Environment contract](docs/architecture/env-contract.md)
- [Deployment target](docs/architecture/deployment-target.md) · [Implementation choices](docs/architecture/implementation-choices.md) · [CI and testing](docs/architecture/ci-testing.md) · [Agent workflow](docs/architecture/agent-workflow.md)

**런북 및 로드맵**
- [Local development](docs/runbook/local-dev.md) · [Container images](docs/runbook/container-images.md) · [k3s base manifests](docs/runbook/k3s-base.md) · [k3d smoke](docs/runbook/k3d-smoke.md) · [OCI Free Tier deployment](docs/runbook/oci-free-tier.md) · [Roadmap](docs/ROADMAP.md)

## 라이선스

Flick은 [Apache License 2.0](LICENSE) 라이선스로 배포됩니다.
