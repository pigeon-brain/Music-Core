# Android 응답·커버 할당 검토

2026-10-04. 실제 Android RSS/USS 수치는 측정하지 않았다. 아래는 소스에서 확인한 할당 경로와 JVM 검사 범위다. Windows의 재생 RSS·USS 목표 달성 근거로 사용할 수 없다.

## 고정 소스 비교

- Media3 1.10.1, Apache-2.0, 커밋 `5fb306449733dd71595700c1227ad6087578c559`의 [MediaSession.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/session/src/main/java/androidx/media3/session/MediaSession.java), [CacheBitmapLoader.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/session/src/main/java/androidx/media3/session/CacheBitmapLoader.java), [DataSourceBitmapLoader.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/datasource/src/main/java/androidx/media3/datasource/DataSourceBitmapLoader.java), [BitmapUtil.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/datasource/src/main/java/androidx/media3/datasource/BitmapUtil.java)를 실제 읽었다. 세션은 기본 이미지 디코딩에 장치별 크기 상한과 공유 Bitmap 변환을 적용하고 마지막 요청 하나를 캐시한다. 기본 크기 제한을 그대로 이용하므로 추가 이미지 캐시나 더 낮은 알림 해상도를 넣지 않았다.
- OkHttp 4.12.0, Apache-2.0, 커밋 `4984568367caaf359b82c452bd28b5e192824d1c`의 [ResponseBody.kt](https://github.com/square/okhttp/blob/4984568367caaf359b82c452bd28b5e192824d1c/okhttp/src/main/kotlin/okhttp3/ResponseBody.kt)를 실제 읽었다. `string()`은 source를 닫으며 문자열을 읽는다. `bytes()`는 전체 바이트 응답을 별도로 만든다. Music Core의 외부 서버 경로는 기존 16MiB 응답 제한 때문에 `string()`을 그대로 호출하지 않는다. 기존 ByteArrayOutputStream에 UTF-8 `toString()`을 적용해 `toByteArray()`가 만들던 완전한 응답 사본 하나를 제거했다. 제한을 넘는 응답은 상한 뒤 한 바이트를 확인한 즉시 거절한다. 원래 UTF-8 계약과 Subsonic 상태·인증 오류 처리도 유지한다.
- 참고 소스는 HTTPS 응답으로만 읽었고 제품에 복사하거나 다운로드 파일을 보관하지 않았다.

## 적용 범위와 보존 계약

- 외부 서버 JSON 응답: 최대 16MiB의 추가 raw byte array 사본을 만들지 않는다. 누적 버퍼·문자열·파싱 객체는 계속 필요하다. 누적 버퍼의 증가 여유와 OkHttp 내부 버퍼가 있으므로 이 값을 전체 메모리 상한이나 실제 절감량으로 표현하지 않는다.
- 오프라인 알림 커버: 기존 최대 8MiB 압축 파일을 `readBytes()`로 읽지 않고 읽기 전용 파일 descriptor에서 경계 검사와 샘플 디코딩을 수행한다. 같은 descriptor를 두 단계 동안 열어 캐시 제거와 경쟁해도 읽는 바이트가 바뀌지 않게 한다. 기존 512px·JPEG 256KiB 제한과 Bitmap 해제, 원본 커버·음원 파일 보존을 유지한다.
- 오디오 버퍼: 두 서비스가 이미 공통 4MiB target과 5~15초, 시작 1초·재버퍼 2초 정책을 사용한다. 추가 축소를 적용하지 않았다.
- 미디어 서비스: 기존 coroutine 취소, 세션·decoder·오프라인 어댑터 해제 경로를 유지한다. 원본 스트림, gapless 다음 곡 준비, 백그라운드 재생, 영속 이력·큐 복구 경로는 변경하지 않았다.
- 재생 캐시는 Media3의 디스크 SimpleCache이고 선행 전송은 한 writer에서 다음 두 곡의 4MiB prefix만 처리한다. 디스크 용량을 RAM 점유량으로 계산하지 않는다. 검색 캐시는 최대 네 질의·30초이며 오프라인 검색 결과는 질의마다 5,000개 제한이다. 큐는 동일 revision에서 공유하고 최대 5,000개 계약을 유지한다.

## 검사 범위

`BoundedJsonResponseTest`는 다중 바이트 UTF-8, 정확한 byte 경계, Content-Length 없는 응답과 틀린 작은 길이, 미리 알려진 초과 길이, 성공·실패의 response 종료를 검사한다. 기존 native Bitmap 검사에 커버 바이트·음원 정보 불변성과 다른 revision 거절을 추가했다. 관련 외부 서버 인증·오프라인 재생·복구 검사는 함께 실행한다.

결과: Gradle 9.6.1·JDK 21·Robolectric API 34에서 **23개 통과** — 새 응답 검사 4개, 외부 연결 3개, 부가 자료·native Bitmap 6개, 실제 ExoPlayer 오프라인 재생 3개, 시스템 재개 7개. Windows 한글 경로는 저장소의 기존 `-Dorg.gradle.jvmargs=-Xmx2048m -Dfile.encoding=COMPAT` 옵션으로 실행했다. 기본 UTF-8 실행에서는 컴파일된 테스트 클래스를 찾지 못했고 해당 옵션 이후 검사를 정상 실행했다. 앱 Kotlin 소스도 컴파일됐다. 테스트 보고서는 Android build의 `test-results/testDebugUnitTest`에 있다.

SDK와 emulator 실행 파일은 있으나 읽기 전용 AVD 목록과 adb 장치 목록은 모두 비어 있었다. 에뮬레이터를 생성·시작하거나 휴대폰을 연결·조작하지 않았다. 실제 휴대폰 RSS/PSS/USS, 알림 이미지 전달, DAC·절전·장시간 재생은 미검증이다. APK 설치나 배포는 이 작업에서 수행하지 않는다.
