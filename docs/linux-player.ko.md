# Linux 플레이어와 앨범 상세 평점 / 0.3.81

## 구현과 배포물

- 앨범 상세 제목 아래의 별점·좋아요는 공통 화면이다. Windows·Linux·Android·웹에 같은 컴포넌트와 연결별 저장 계약을 사용한다. 0점에서도 별이 보이며 0.5점 간격·같은 점수 다시 눌러 해제를 지원한다.
- Linux x86_64 기본 패키지는 Electron·공통 Controller·독립 파일 모드를 포함한다. 원격 Core/OpenSubsonic 연결도 같은 공급자를 사용한다. Python 로컬 Core는 기본 패키지에 포함하지 않는다.
- `MusicCore-0.3.81-linux-x64.tar.gz`와 SHA-256 파일을 생성한다. 압축 해제 후 `./MusicCore`, 앱 메뉴 등록은 `sh install.sh`다. [상세 실행·빌드 안내](../platforms/desktop/linux/README.md).
- Windows 0.3.81 업데이트와 Android 0.3.81-dev APK에 공통 화면을 포함한다. 서버 API 변경은 없다.

## 확인 범위

- 공통 TypeScript 검사·Vite 빌드 통과, Android debug APK 빌드 통과.
- 출력 조회·인증·프로필 자동 검사 12건 통과. PipeWire 3건·PulseAudio 2건을 포함하며, 다른 프로세스의 출력으로 오인하지 않고 여러 출력은 미확인으로 처리한다.
- Ubuntu 24.04 x86_64 / WSLg에서 실제 패키지 실행. Chromium 샌드박스를 끄지 않고 별도 일반 UID·임시 프로필을 사용했다.
- 독립 로컬 파일: 48kHz·16bit·2채널·40초 무음 WAV 검색·앨범 조회·디코딩·재생 위치 진행·20초 탐색·일시정지 확인.
- 앨범 별점 2.5점 지정·해제·4.5점 지정, 좋아요, 상세 재진입 및 앱 종료·재시작 후 유지 확인.
- `install.sh`의 앱 메뉴 등록을 별도 임시 홈에서 확인.
- 390×844 모바일 화면에서 앨범 평점이 표시되고 가로 화면 넘침이 없는지 확인.

이 검증은 무음 테스트 음원의 실제 디코더 동작이며 스피커 청음이나 DAC 형식 검증은 아니다. 다른 Linux 배포판, 네이티브 Wayland, Bluetooth, 원격 서버 장시간 재생, Linux에서 별도 빌드한 로컬 Core는 추가 실환경 검증이 필요하다. MPRIS·독점 ALSA·AppImage/deb는 구현 범위에 포함하지 않았다.
