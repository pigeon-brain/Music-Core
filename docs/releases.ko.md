# 버전과 검증 상태

## [0.7.8 미리보기](https://github.com/pigeon-brain/Music-Core/releases/tag/v0.7.8)

[변경 사항](../.github/releases/0.7.8-notes.ko.md)과 [설치 방법](../README.ko.md)을 확인하세요. Windows는 미서명 설치본이고 Android는 개발 서명 APK입니다. 이번 버전은 릴리즈 페이지에서 직접 설치합니다. 아래 정식 서명과 실기기 검증 절차는 정식 배포를 위한 조건입니다.

## 0.5.0 개발 미리보기

서버와 플레이어 소스를 기준으로 Windows, Linux, Android 패키지를 준비합니다. 공식 서명과 실제 기기에서의 설치·업데이트 검증은 [출시 로드맵](release-roadmap-0.5.ko.md)에서 관리합니다.

## 정식 릴리스 준비

정식 후보에는 새 버전을 사용하고, 게시된 0.7.8 미리보기 설치본에서 정식 후보로 업데이트하는 과정을 시험합니다. Android는 기존 앱의 업데이트 호환성을 위해 같은 앱 ID와 서명을 사용하고 버전 코드를 높입니다. 설치본 이름과 표시 버전의 `-dev` 접미사는 기존 업데이트 프로토콜이 요구합니다.

1. 같은 소스 커밋의 Windows, Linux, Android CI 후보를 준비합니다. Windows 설치 프로그램과 Android APK는 로컬에서 서명합니다. 업데이트 피드에는 실제 배포할 설치본 세 개의 이름, 크기와 해시를 기록합니다.
2. 실제 Windows·Linux·Android 기기에서 신규 설치, 앱 내 업데이트, 설정과 저장곡 보존, 오프라인 재생 및 출력 복구를 확인합니다. Windows는 운영체제의 게시자 서명 확인, Linux는 실패한 업데이트 복원, Android는 잠금 화면 제어와 Bluetooth 복구도 확인합니다. Core는 디스크 교체, 네트워크 저장소 복구, PostgreSQL 백업 복원, 네트워크 변경 후 재생 재개를 시험합니다.
3. 검증한 파일의 SHA-256과 결과를 `qualification`에 기록합니다. 실제 주소, 장치 이름, 사용자 정보와 원본 로그는 로컬에 둡니다. 업데이트 피드와 검증 기록은 기존 배포자 Ed25519 키로 각각 로컬에서 서명합니다.
4. `GITHUB_REPOSITORY=pigeon-brain/Music-Core`를 설정하고, 인증된 `gh`, OpenSSL, `osslsigncode`, Android SDK Build Tools, NSIS를 읽을 수 있는 `7zz` 또는 `7z`, `-offset`을 지원하는 `unsquashfs`를 준비합니다. `python3 scripts/finalize_github_release.py <version>.json --windows-setup <signed.exe> --android-apk <signed.apk>`로 먼저 검증합니다. 검증기는 서명된 설치본을 포함한 최종 배포 파일에 공개 검사를 적용합니다. 기본 실행은 GitHub에 쓰기 작업을 하지 않습니다. 검증이 끝난 동일한 입력으로 `--publish`를 지정하면 초안의 자산 해시를 확인한 뒤 정식 릴리스로 게시합니다.

게시를 재시도할 때는 같은 태그의 초안을 찾습니다. 제목, 본문, 대상 커밋과 기존 첨부가 검증한 내용과 일치해야 재개할 수 있습니다. 게시 직전에도 초안과 첨부 파일을 다시 확인합니다.

CI와 서명 폴더의 `SHA256SUMS`는 로컬 대조에 사용합니다. 공개 릴리스에는 별도 체크섬 파일을 붙이지 않고 GitHub가 계산한 파일별 SHA-256을 다시 대조합니다.

소스 아카이브는 후보 Git 트리의 제품 소스 및 검증된 CI 아티팩트에서 가져온 아카이브의 SHA-256과 대조합니다.

요청 JSON에는 `version`, `source_commit`, `source_tree`, `controller_files`, `windows`, `linux`, `android`, `update_notes`, `update_feed`, `update_signature`, `qualification`, `qualification_signature`를 넣습니다. 플랫폼별 CI 아티팩트는 `run`, `id`, `sha256`으로 지정합니다. Android는 `certificate_sha256`과 `version_code`도 넣습니다. 릴리스 설명은 후보 커밋의 `.github/releases/<version>-notes.ko.md`에서 읽습니다.

### CI 후보 준비

인증된 `gh`를 사용하는 아래 명령은 지정한 커밋과 두 CI 실행을 대조하고 Windows·Linux·Android의 아티팩트 ID와 SHA-256을 출력합니다. 아티팩트 다운로드 없이 검토하려면 `--stage`를 생략합니다.

```bash
python3 scripts/prepare_release_candidates.py --source "$candidate_commit" \
  --windows-run "$windows_run_id" --player-run "$player_run_id" \
  --stage signing-inputs
```

`--stage`를 지정하면 아티팩트 해시와 내부 체크섬을 확인하고, 세 플레이어 패키지와 독립 Core에 포함된 Controller 파일을 대조합니다. 새 폴더에는 Windows·Android 서명 입력, Linux AppImage, Core 패키지, `candidate-inputs.json`과 `SHA256SUMS`를 남깁니다. 서명하기 전에 해당 폴더에서 `sha256sum -c SHA256SUMS`로 파일을 대조합니다. `candidate-inputs.json`의 필드를 게시 요청에 옮기고, 서명한 Windows 설치본과 Android APK는 별도의 검증용 `candidate` 폴더에 둡니다. 두 Linux 파일도 같은 검증용 폴더에 복사합니다.

### 설치본 서명 확인

아래 명령은 `candidate` 폴더를 만든 뒤, `version`에 후보 버전을 설정해 실행합니다.

Android는 0.7.8 APK에 사용한 키로 CI의 미서명 APK를 서명합니다. 아래 예에서 `android_keystore`는 로컬 키 저장소 경로입니다. 두 APK의 서명이 모두 유효하고 인증서 SHA-256 지문과 앱 ID가 일치하는지 확인합니다. 후보 버전 코드는 0.7.8보다 높아야 합니다. [Android apksigner 문서](https://developer.android.com/tools/apksigner)

```bash
apksigner sign --ks "$android_keystore" \
  --out "candidate/MusicCore-${version}-dev.apk" \
  "signing-inputs/MusicCore-${version}-unsigned.apk"
apksigner verify --print-certs previous/MusicCore-0.7.8-dev.apk
apksigner verify --print-certs "candidate/MusicCore-${version}-dev.apk"
aapt2 dump badging previous/MusicCore-0.7.8-dev.apk
aapt2 dump badging "candidate/MusicCore-${version}-dev.apk"
```

Windows는 CI 설치본의 복사본에 운영 인증서로 서명합니다. 아래 예는 인증서 저장소에서 `signingCertThumbprint`로 인증서를 선택합니다. 서명 후 SignTool의 Authenticode 검증을 통과해야 합니다. `/sha1`은 인증서를 선택하는 지문 옵션이고, 설치 파일 서명과 검증 기록의 인증서 지문에는 각각 SHA-256을 사용합니다. [Microsoft SignTool 문서](https://learn.microsoft.com/en-us/windows/win32/seccrypto/signtool)

```powershell
$setup = "candidate/MusicCore-${version}-Setup-x64.exe"
Copy-Item "signing-inputs/MusicCore-${version}-Setup-x64.exe" $setup
signtool sign /sha1 $signingCertThumbprint /fd SHA256 $setup
signtool verify /pa /v $setup
```

### 실제 기기 검증 기록

`candidate`에 후보의 Windows 서명 설치본, Android 서명 APK, Linux AppImage, CI에서 받은 `music-core-go-<트리 앞 12자리>-linux-amd64.tar.gz`를 둡니다. `previous`에는 게시된 0.7.8의 플랫폼별 설치본을 원래 이름으로 둡니다. 이전 Windows 파일은 `MusicCore-0.7.8-Setup-x64-unsigned.exe`이며 새 버전은 서명된 설치본만 정식 배포할 수 있습니다. 인증된 `gh`로 이전 설치본의 해시를 게시본과 대조한 뒤 검증 기록을 만듭니다. `windows_signer_sha256`은 Windows 운영 서명 인증서의 SHA-256 지문입니다.

```bash
python3 scripts/finalize_github_release.py prepare-qualification \
  --source "$candidate_commit" --previous-version 0.7.8 \
  --candidate-dir candidate --previous-dir previous --signing-inputs signing-inputs \
  --windows-signer-sha256 "$windows_signer_sha256" --output qualification.json
```

`--signing-inputs`를 지정하면 기록을 만들기 전에 Windows 서명과 설치본 내용, Android 앱 ID·서명·버전 코드, Linux AppImage와 Core 패키지를 CI 후보와 대조합니다. Android 서명은 게시된 이전 설치본과도 일치해야 합니다.

새 기록의 `checks`는 모두 `false`입니다. 실제 기기 시험에 사용할 업데이트 목록은 같은 기록과 설치본에서 생성합니다. 후보 커밋의 릴리스 설명에 있는 목록 항목을 사용하며, 설치본이 바뀌면 생성을 중단합니다.

```bash
python3 scripts/finalize_github_release.py prepare-update-feed qualification.json \
  --candidate-dir candidate --output player-update.json
```

생성된 JSON 파일을 그대로 서명합니다. `publisher_key`는 기존 배포자 Ed25519 키의 로컬 경로입니다. [OpenSSL pkeyutl 문서](https://docs.openssl.org/3.5/man1/openssl-pkeyutl/#ed25519-and-ed448-algorithms)

```bash
openssl pkeyutl -sign -rawin -inkey "$publisher_key" \
  -in player-update.json -out player-update.sig.bin &&
openssl base64 -A -in player-update.sig.bin > player-update.sig
```

새 프로필에서 후보를 설치하는 시험과, 0.7.8에서 기존 프로필을 만든 뒤 앱 안에서 업데이트하는 시험을 따로 진행합니다. 앱 내 업데이트는 별도의 인증된 HTTPS 검증용 Core에서 수행합니다. `MUSIC_PLAYER_UPDATES_DIR`에 생성한 `player-update.json`과 배포자 키로 서명한 `player-update.sig`를 두고, `files/<후보 버전>/`에 서명과 해시를 확인한 설치본을 둡니다. 게시 요청의 `update_feed`에는 생성한 JSON을, `update_notes`에는 그 안의 `notes`를 넣습니다.

기존 플레이어에 검증용 HTTPS Core 연결을 저장하고 그 연결을 선택한 뒤 업데이트를 확인합니다. 버전 정보와 함께 앱 내 다운로드가 제공되는지 확인합니다. 버전 정보만 표시되면 검증용 Core의 비공개 업데이트 경로와 서명 헤더를 점검합니다. 로컬 HTTP Core와 정적 버전 정보만으로는 앱 내 설치를 검증할 수 없습니다.

이전 프로필에는 설정, 오프라인에 저장한 곡, 같은 곡이 두 번 들어간 큐를 준비합니다. 업데이트 뒤 저장곡을 네트워크 없이 재생하고, 재생 중 출력 장치를 바꿔 위치와 해당 장치의 음량 보정 설정을 확인합니다. Windows는 운영체제의 게시자 검증, Linux는 시작에 실패한 업데이트의 이전 실행 파일 복원, Android는 잠금 화면과 Bluetooth 재연결을 추가로 확인합니다. Core는 별도 검증 라이브러리와 DB에서 디스크 교체, 네트워크 저장소 복귀, 백업 복원 및 네트워크 전환 뒤 재생을 확인합니다.

실제로 통과한 검사만 `true`로 기록합니다. 모든 검사를 통과하면 아래 명령으로 배포 검증기와 동일한 서명 입력을 만듭니다. 업데이트 피드의 서명 입력은 UTF-8 JSON에 두 칸 들여쓰기와 마지막 줄바꿈을 사용합니다. 검증 기록과 피드의 서명은 요청에 Base64 문자열로 넣습니다.

```bash
python3 scripts/finalize_github_release.py qualification-signing-input qualification.json \
  --output qualification-to-sign.json
openssl pkeyutl -sign -rawin -inkey "$publisher_key" \
  -in qualification-to-sign.json -out qualification.sig.bin &&
openssl base64 -A -in qualification.sig.bin > qualification.sig
```

게시 요청의 `update_signature`에는 `player-update.sig`의 문자열을, `qualification_signature`에는 `qualification.sig`의 문자열을 넣습니다.

## Linux Core 교체 전후의 로컬 검증

교체 계획은 `schema_version`이 1인 JSON입니다. `old`와 `new`에 각각 `source_commit`, `source_tree`, `version`, `binary_sha256` 및 Controller 파일의 상대 경로, 바이트 수, SHA-256을 담은 `controller_files` 목록을 넣습니다. 각 목록 항목의 키는 `path`, `bytes`, `sha256`입니다. 기존 배포 기록과 새 패키지의 검증 기록에서 값을 가져오고, 계획 파일의 SHA-256은 운영자가 호출 전에 별도의 신뢰 경로에서 확보합니다.

```bash
python3 scripts/verify_core_promotion.py --stage preflight \
  --plan "$plan" --expected-plan-sha256 "$trusted_plan_sha256" \
  --pid "$main_pid" --package-root "$active_package" --controller-root "$active_controller"
```

서비스 관리자가 보고한 현재 메인 PID를 사용합니다. Controller 경로는 호출자가 현재 서비스 설정에서 가져옵니다. 로컬 검증의 범위는 전달된 디렉터리입니다.

구형 Core의 `BUILD.json`에 커밋과 버전이 없는 경우 계획의 `schema_version`을 2로 설정하고 `legacy_old`에 `archive_sha256`과 `deployment_receipt_sha256`을 고정합니다. `preflight`에 `--legacy-old-archive`와 `--legacy-old-receipt`를 지정합니다. 기존 배포 기록에는 `server_and_web_deployed: true`, `runtime_sha256`, `source_commit`, `source_tree`, `version`, `binary_sha256`이 있어야 합니다. 검증기는 고정된 배포 기록과 아카이브, 아카이브의 트리·바이너리·Controller, 실행 중인 패키지를 대조합니다. `postflight`에서는 새 패키지의 `BUILD.json`에서 커밋과 버전을 확인합니다.

배포 작업이 다른 서비스·파일 변경과 겹치지 않는 상태에서 교체 직전에 실행하고, 종료 코드가 0일 때만 교체합니다. 교체 뒤에는 현재 PID와 경로를 다시 읽어 `postflight`를 실행합니다. 표준 출력에는 경로나 인증 정보 없이 단계, 결과, 확인한 해시가 남습니다. 백업 복원 시험은 별도로 수행합니다.

실제 서비스 응답까지 검증하려면 `postflight`에 `--http-base-url "$core_origin"`을 추가합니다. 배포 작업에서는 `success`와 `http_checked`가 모두 `true`인 기록을 요구합니다. HTTP 검사를 생략한 `postflight`는 로컬 확인만 기록합니다. 검사기는 시스템 CA로 HTTPS를 검증하고, 평문 HTTP는 숫자로 표기한 루프백 주소에서만 사용합니다. 리디렉션을 따르지 않습니다.

Go Core가 제공하는 `/`, `/connect.html`, `/THIRD_PARTY_NOTICES.txt`, `/Unicode-LICENSE.txt` 및 `/assets/` 아래의 예상 공개 파일을 읽어 Content-Type, 바이트 수와 SHA-256을 대조합니다. 그 외 루트 파일은 로컬에서만 확인합니다. `/assets/` 아래의 소스 맵 및 지원하지 않는 파일 형식은 검증 실패로 처리합니다. `/health`에서 PostgreSQL과 Go 독립 실행 상태를 확인합니다. 인증 상태도 확인하려면 `--http-credential-file "$service_env"`에 운영 서비스의 기존 권한 제한 설정 파일을 지정합니다. 이 옵션을 쓸 때는 해당 서비스 토큰을 받을 권한이 있는 Origin을 지정합니다. 스크립트는 `MUSIC_CORE_TOKEN` 한 항목만 파싱해 해당 Origin의 `/api/status`에 보내며 파일을 셸로 실행하지 않습니다.

### 빌드 보관과 용량 제한

CI 후보 아티팩트의 기본 보관 기간은 7일입니다. 게시 전 후보의 Windows·Linux·Android 설치본, 대응 소스와 검증 기록은 한 세트로 보존합니다. 보관 기간이 지나기 전에 다음 중 하나를 완료합니다.

- 검증된 릴리스로 게시하고 게시 파일의 해시를 다시 확인합니다.
- 아직 게시할 수 없으면 필요한 전체 후보를 로컬에 보존하고 아티팩트 원본 해시, 내부 체크섬, 소스 커밋·트리를 검증합니다.

이전 CI 아티팩트를 정리할 때는 아티팩트 ID, 실행 ID, 플랫폼 작업의 성공 여부, 소스 커밋, 크기와 해시를 고정해 삭제 직전에 다시 대조합니다. 묶음 워크플로가 실패했어도 다른 플랫폼 작업만 실패했을 수 있으므로 해당 플랫폼의 업로드 결과를 따로 확인합니다.

같은 커밋을 빌드한 두 실행도 ZIP 바이트가 같다는 보장은 없습니다. 동일한 ZIP의 보존 여부와 같은 버전의 소스·설치본 보존 여부를 구분합니다. 고유 실행 아카이브를 폐기하면 그 ZIP과 다운로드 링크는 복구할 수 없으며, 다른 실행의 보존본으로 이를 재현했다고 보고하지 않습니다. 보존한 버전의 대응 소스와 설치본이 불완전하면 정리 대상에서 제외합니다.

삭제 후에는 대상 조회가 404인지, 보존 대상과 릴리스 자산의 해시가 그대로인지, 전체 목록에서 예상한 항목만 사라졌는지 확인합니다. 캐시와 릴리스 자산은 CI 후보 아티팩트와 별도로 관리합니다.

업로드 용량 제한으로 실패하면 같은 빌드를 즉시 반복하지 않습니다. 삭제한 파일의 목록에서 제외된 사실과 업로드 한도가 회복된 사실도 구분합니다. 새 빌드가 필요한 소스 수정과 한도 회복 확인을 함께 고려해 다음 실행을 결정합니다.

### 로컬 빌드의 서명 입력 준비

세 플랫폼을 로컬에서 빌드한 경우 아래 명령으로 서명용 입력을 준비합니다. Windows 설치본, Linux AppImage·서버 패키지, Android 미서명 APK의 Controller가 일치하고 소스와 빌드 출처가 검증된 경우에만 입력 폴더를 만듭니다.

```bash
python3 scripts/prepare_release_from_builds.py --source "$candidate_commit" \
  --windows "$windows_build_dir" --linux "$linux_build_dir" \
  --android "$android_build_dir" --stage signing-inputs
```

로컬 입력은 서명과 기기 검증에 사용할 수 있습니다. 기존 정식 GitHub 게시 명령은 CI 아티팩트 출처를 요구합니다.
