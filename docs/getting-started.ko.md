# Music Core 시작하기

기존 음악 서버를 쓰는 경우 데스크톱 또는 Android 앱에서 소스를 추가하고 서버 종류, 접속 주소, 계정 정보를 입력합니다. 지원 범위는 [소스별 연결](player-sources.ko.md)에서 확인할 수 있습니다.

자체 서버를 쓰는 경우 [Linux](../deploy/go-linux/README.ko.md) 또는 [Windows](../deploy/go-windows/README.ko.md) 안내를 따라 PostgreSQL과 Music Core를 준비합니다. 음악 폴더를 등록하고 스캔한 뒤 앱이나 웹 브라우저에서 연결합니다. 외부 접속이 필요한 경우 사용하는 서버 환경의 HTTPS와 접근 제어를 적용하세요.

앱 업데이트 전에는 연결 설정과 보관한 음악이 있는 앱 데이터 폴더를 유지합니다. 서버를 업데이트할 때는 데이터베이스와 인증 설정을 함께 백업합니다.
