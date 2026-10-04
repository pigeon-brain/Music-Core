# 로컬 가사 읽기 메모리 제한

Windows·Linux 공통 Desktop 파일 공급자의 가사 읽기를 수정했다. 기존에는 `.lrc` 또는 `.txt` 전체를 UTF-8 문자열로 만든 뒤 1Mi 문자 제한을 검사했다. 너무 큰 파일도 검사 전에 전체 문자열을 할당했다.

이제 Node `FileHandle.read`로 **64KiB 버퍼 하나**를 재사용하고 `StringDecoder`로 UTF-8을 디코딩한다. 누적 `String.length`가 기존의 **1,048,576 UTF-16 코드 단위**를 초과하면 읽기를 중단하고 `finally`에서 파일을 닫는다. 한국어 파일의 바이트 크기를 ASCII와 같은 값으로 제한하지 않는다. 파일 크기·태그·음원은 변경하지 않는다.

- `.lrc` 우선, 없는 경우·읽기 실패에는 `.txt` fallback, 둘 다 없으면 빈 가사라는 기존 계약을 유지한다.
- 너무 큰 `.lrc`는 오류를 반환한다. `.txt`로 되돌아가 크기 오류를 숨기지 않는다.
- 청크 사이에 걸친 UTF-8·여러 타임스탬프·가사 정렬을 유지한다.
- sidecar의 realpath도 등록된 음악 root 안에 있어야 한다. root 안의 파일 링크는 사용할 수 있지만 root 밖의 링크를 읽지 않는다. 파일 위치를 동시에 바꾸는 다른 프로세스까지 격리하는 새 저장소 샌드박스라는 뜻은 아니다.

## 참고한 실제 upstream

제품에 포함된 Electron 44.5.1 / Node 24.21.0 내장 소스의 SHA-256은 Node 고정 commit **`955266bfdd854cd280dffd47548673914484e4c0`**의 [internal/fs/promises.js](https://github.com/nodejs/node/blob/955266bfdd854cd280dffd47548673914484e4c0/lib/internal/fs/promises.js)와 [string_decoder.js](https://github.com/nodejs/node/blob/955266bfdd854cd280dffd47548673914484e4c0/lib/string_decoder.js) 원본과 완전히 일치했다. FileHandle.read의 offset/length 검증·닫힌 FD 오류·작업 종료 참조 처리, close Promise와 실패 전달, decoder의 write/end를 실제 읽었다. 이 기존 API를 사용하며 upstream 소스를 복사하거나 별도 의존성을 추가하지 않았다. Node 소스 라이선스는 MIT다.

개발 Node 24.12.0의 고정 commit `70f6b58ac655234435a99d72b857dd7b316d34bf`도 CRLF→LF 정규화 후 내장 소스와 일치했다. decoder 내부 C++를 별도로 분석했다는 주장은 하지 않는다.

## 필요한 검증과 한계

기존 0.3.90 소스를 테스트 프로세스에서만 로드해 전체 읽기 금지·조기 중단 검사의 실패를 재현했다. 제품 소스를 과거 버전으로 덮어쓰지 않았다.

수정 후 개발 Node에서 새 가사 검사 4개와 기존 LocalFiles 검사 3개가 통과했다. 실제 Desktop의 Electron/Node 런타임에서도 새 4개가 통과했고 skip은 0개였다. 8MiB fixture가 제한을 넘을 때 읽은 양은 **1MiB+64KiB 이하**이며 FD 닫기를 확인했다. 다중 바이트 허용·LRC 크기 오류·TXT fallback·빈 가사·root 밖/안의 실제 파일 symlink를 확인했다. 임시 DB·음원·sidecar는 각 검사 종료 때 삭제했다.

Linux에서도 기존 0.3.90 아카이브의 Electron 실행파일과 필수 런타임 파일만 임시 추출하여 같은 Node 모드에서 새 4개가 통과했다. fail/skip은 0개이며 실제 Linux 파일 symlink와 `O_NONBLOCK` 경로도 실행했다. 첫 기동은 필수 V8 snapshot 파일 누락으로 검사 시작 전 실패했고, 해당 런타임 파일을 추가한 뒤 기능 검사는 한 번 실행했다. GUI·설정·의존성 다운로드·일반 재생 측정은 없었다. 전용 실행 프로세스·추출본·fixture는 종료·정리했다.

이 변경은 큰 sidecar를 읽는 경로의 급증을 방지한다. 일반 재생 USS/RSS·CPU의 개선율을 측정한 것은 아니다. 기존 가사 없는 재생 fixture의 수치에 이 변경의 절감을 더하지 않는다. 배포·실기기 확인과 소스 검증을 구분한다.
