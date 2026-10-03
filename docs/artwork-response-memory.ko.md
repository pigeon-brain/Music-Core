# 커버 응답의 메모리 경계

공통 Controller의 커버 요청은 기존 8MiB 제한을 **받는 도중** 검사한다. 이전에는 `response.blob()`로 전체 본문을 받은 뒤 검사해, 서버가 잘못된 길이나 큰 오류 응답을 보내면 제한보다 큰 본문을 먼저 보관했다. Content-Length가 없거나 거짓이어도 실제 받은 바이트로 검사하고 초과·오류 때 reader를 취소하고 해제한다. 비정상 HTTP·지원하지 않는 이미지 형식·명시된 초과 길이는 읽기 전에 취소한다.

정상 커버의 원본 바이트·384/960px 요청·JPEG/PNG/WebP 지원은 유지한다. 이미지를 다시 압축하거나 원본을 수정하지 않는다. 64KiB 조각으로 Blob을 만들어 작은 네트워크 chunk마다 목록 항목을 보관하지 않고, 완성된 Blob 핸들을 합친다. JS에 전체 본문 ArrayBuffer를 추가로 보관하는 구조는 피했다. Chromium 내부·GPU 디코딩 메모리 전체를 8MiB로 제한한다는 뜻은 아니다.

## 실제 소스 대조

- Undici 7.16.0 / MIT / `7392d6f9f565e550e9047458c275ae77aeaefbb9`, [body.js](https://github.com/nodejs/undici/blob/7392d6f9f565e550e9047458c275ae77aeaefbb9/lib/web/fetch/body.js): `blob()`은 `consumeBody`/`fullyReadBody`로 전체 바이트를 받은 다음 Blob을 만든다. 코드 분석용으로 확인했으며, Chromium fetch 구현을 Undici와 동일하다고 해석하지 않는다.
- 실제 Electron 44.5.1의 Chromium 152.0.7977.130 / BSD / `2c592105bbcd9490a9894df48d0fe59b2c512651`, [blob.cc](https://chromium.googlesource.com/chromium/src/+/2c592105bbcd9490a9894df48d0fe59b2c512651/third_party/blink/renderer/core/fileapi/blob.cc): `PopulateBlobData`의 ArrayBuffer는 `AppendBytes`, Blob은 `AppendTo`/`AppendBlob`으로 처리한다. 전체 ArrayBuffer 목록으로 마지막 Blob을 만드는 대신 Blob 조각을 합치는 근거다. 다른 WebView 버전의 내부 복사량까지 보장하지 않는다.

소스는 메모리에서 읽었고 제품 코드에 편입하지 않았다. 새 라이브러리·강제 GC·재생 버퍼 제한은 추가하지 않았다.

## 확인 범위

커버 관련 13개 검사 통과: 기존 캐시 공유·인증·음수 캐시·요청 취소·동시성·유휴 만료에 더해, 8MiB 경계의 실제 fragmented stream 바이트 일치, 무한 초과 응답의 중단, 거짓/누락 길이, 비정상 응답의 읽기 전 취소, 연결 오류 뒤 reader 해제를 확인했다. TypeScript 검사 통과.

정상 재생 중 USS/RSS 감소율은 측정하지 않았다. 이 변경은 잘못된 큰 응답의 보관을 제한하는 개선이며, 정상 Windows 재생 USS 112.49MiB / RSS 합계 600.43MiB를 추가로 줄였다고 주장하지 않는다. 해제한 메모리가 OS 상주 페이지에서 즉시 사라지는지도 별개다.
