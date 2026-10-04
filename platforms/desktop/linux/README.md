# Music Core Linux 플레이어

Linux x86_64용 공통 데스크톱 플레이어입니다. 음악 Core 서버·Navidrome/OpenSubsonic 직접 연결, 로컬 음악 폴더의 독립 파일 재생, 다운로드·가사·별점·이퀄라이저·미니 플레이어를 사용합니다.

**0.3.93 배포본에는 Linux용 네이티브 로컬 Core가 포함됩니다.** 별도 Python 설치 없이 **이 컴퓨터에서 시작**을 사용할 수 있습니다. 이 배포본은 **glibc 2.38 이상**이 필요하며, 실행 검증 환경은 **Ubuntu 24.04 x86_64 / WSLg**입니다. 다른 배포판·네이티브 Wayland·Bluetooth·물리 DAC는 별도 확인이 필요합니다.

## 실행과 앱 메뉴 등록

압축을 사용자 소유의 고정 폴더에 풉니다. 폴더 전체가 필요합니다.

```bash
tar -xzf MusicCore-0.3.93-linux-x64.tar.gz
cd MusicCore-linux-x64
./MusicCore
# 이 위치를 유지할 경우 앱 메뉴에 등록 (Python 3 필요)
sh install.sh
```

일반 데스크톱 사용자로 실행하세요. Chromium 샌드박스를 유지하며 `--no-sandbox`를 추가하지 않습니다. 앱 메뉴 등록은 현재 압축 해제 위치를 참조합니다. 폴더를 이동했다면 `sh install.sh`로 다시 등록합니다. 앱 메뉴에서 제거하려면 `${XDG_DATA_HOME:-$HOME/.local/share}/applications/org.musiccore.desktop.desktop`만 삭제합니다.

glibc 2.38 이상과 GTK 3·NSS·ALSA·GBM 등이 있는 Linux 데스크톱 환경이 필요합니다. glibc 요구는 0.3.93 배포본에 포함된 네이티브 구성 요소를 포함한 기준이며 모든 Linux 배포판의 실행을 보장하지 않습니다. X11·Wayland의 실행과 실제 오디오 지원은 배포판 환경에 따라 확인해야 합니다. 설정은 `${XDG_CONFIG_HOME:-$HOME/.config}/music-core-desktop`에 보관되며 앱 폴더 밖에 있으므로 업데이트 때 유지합니다.

Ubuntu 24.04에서 필요한 패키지가 빠져 있다면 다음을 설치합니다. Noto CJK 폰트는 한글·일본어가 네모로 표시되는 것을 방지합니다.

```bash
sudo apt install libgtk-3-0t64 libnss3 libasound2t64 libgbm1 fonts-noto-cjk pulseaudio-utils
```

## 연결과 기능

- 첫 실행에서 **Core 서버 연결**, **Navidrome / OpenSubsonic 연결**, **이 컴퓨터에서 시작**, **음악 폴더 선택**을 사용합니다.
- **음악 폴더 선택**은 독립 파일 모드이며 Python Core를 실행하지 않습니다. **이 컴퓨터에서 시작**은 포함된 로컬 Core를 실행합니다. 앱 종료 때 로컬 Core도 종료하며 DB는 설정 폴더의 `local-core/library.db`에 유지합니다.
- 변환 재생에는 **별도 FFmpeg 실행 파일**이 PATH에 있어야 합니다. FFmpeg는 내장 Core 패키지에 포함하지 않습니다. FFmpeg가 없을 때는 지원되는 원본 파일을 **원본** 품질로 재생합니다.
- GNOME Keyring/libsecret 또는 KWallet이 사용 가능하면 로그인 정보를 암호화해 기억합니다. 보안 저장소가 없는 환경에서는 **로그인 정보 기억**을 해제해 이번 실행에서만 연결합니다.
- PipeWire의 `pw-dump`가 있으면 실제 앱의 출력 연결과 장치 형식을 조회합니다. PulseAudio만 있는 환경은 `pactl`로 연결을 조회합니다. 출력 조회가 실패해도 일반 음악 재생은 사용할 수 있으며 확인하지 못한 값은 미확인으로 표시합니다.
- Windows 작업표시줄 미리보기·MusicBee 직접 읽기·Windows 출력 도우미는 Linux에 포함되지 않습니다. 미니 창은 공통 플레이어의 **미니 재생기로** 버튼으로 사용합니다.
- 직접 ALSA·독점 출력·동기 다중 출력·Linux MPRIS 제어는 아직 구현하지 않았습니다.

## 소스 빌드

프로젝트 루트에서 실행합니다. Node.js와 npm이 필요합니다.

```bash
(cd controller && npm ci && npm run build)
(cd platforms/desktop && npm ci && npm run package:linux)
python3 scripts/package_linux_archive.py platforms/desktop/dist/MusicCore-linux-x64
```

결과는 `platforms/desktop/dist/MusicCore-linux-x64` 폴더와 같은 경로의 버전별 `.tar.gz`입니다. 이 기본 개발 명령은 Electron 런타임을 포함하며 로컬 Core는 제외합니다. 0.3.93 릴리스와 같이 로컬 Core까지 포함하려면 아래 명령을 사용합니다.

로컬 Core 포함은 Linux에서 Python 가상환경·Core 의존성과 `pyinstaller==6.20.0`을 설치한 다음 `platforms/desktop/build-local-core.py`를 실행하고 `npm run package:linux -- --with-local-core`로 만듭니다. Windows Core 실행 파일은 Linux 패키지에 포함할 수 없습니다. 빌드 환경이 바뀌면 결과물의 glibc 최소 버전과 실행 확인도 다시 확인합니다.

Windows 빌드와 같은 소스를 사용할 때는 Linux Core를 별도 경로에 준비할 수 있습니다. 프로젝트 루트에서 Linux Python 가상환경으로 다음을 실행합니다.

```bash
python platforms/desktop/build-local-core.py \
  --dist-dir .local/linux-core-stage/dist \
  --work-dir .local/linux-core-stage/work \
  --spec-dir .local/linux-core-stage/spec \
  --snapshot-dir .local/linux-core-stage/controller-snapshot
(cd platforms/desktop && node package.cjs linux \
  --local-core-dir=../../.local/linux-core-stage/dist/MusicCoreLocal)
```

`--local-core-dir`는 Linux ELF와 `_internal`·라이선스가 있는 디렉터리를 지정하며 로컬 Core 포함을 선택합니다. 기본 Windows `native/core` 폴더를 덮어쓰지 않습니다. snapshot 디렉터리는 프로젝트 `.local` 아래의 새 디렉터리여야 하며 빌드 종료 때 삭제됩니다. 옵션을 생략하면 기존 기본 빌드 경로를 사용합니다.
