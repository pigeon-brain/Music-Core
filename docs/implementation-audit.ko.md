# 요구사항 대비 구현 현황

검토: **2026-10-04, 제품 소스·패키지 0.3.90**. [최종 개발안](source/platform-plan.ko.md) 전체와 [추가 기능](source/feature-addendum.ko.md) 전체, `AGENTS.md`의 공통 구조·독립 서버/플레이어·배포 기준을 현재 소스와 개별 검증 문서에 대조했다. **전체 목표는 진행 중이다.** 이전 버전의 검사·측정·기기 확인은 해당 시점 근거이며 최신 버전의 전체 재검증을 뜻하지 않는다. 이 감사 자체는 제품 검사나 서버 작업을 반복하지 않았다. 0.3.89의 규칙 정합성은 [별도 근거](local-rule-parity.ko.md), 설치본 측정은 [플레이어 보고서](player-optimization.ko.md), 게시·설치 상태는 [배포 문서](releases.ko.md)에 기록한다. 패키지 생성과 GitHub 게시·실제 서버 적용은 각각 구분한다.

**구현**은 실제 코드와 연결된 기능, **패키지**는 빌드·첨부된 산출물, **실행 확인**은 API/브라우저/앱에서 확인한 범위, **실기기 확인**은 휴대폰·차량·물리 출력에서 확인한 범위다. 단위 검사나 WSLg 재생으로 휴대폰·DAC 확인을 대신하지 않는다. 초기 기록은 [검증 상태](status.ko.md), 버전별 변화는 [변경 기록](../CHANGELOG.md)에 남긴다.

0.3.90의 최신 실제 재생·목표 충족과 미달·Android 보류는 [성능 비교](performance.ko.md)에 기록했다. 공통 참조/선호도·Android 종료/상태 인코딩·SQLite PostgreSQL import를 줄였으며 실제 Windows 설치·서버 적용을 확인했다. 아래 기존 기능 검사 근거는 각 버전의 범위이며 최신 전체 재검증으로 바꾸지 않는다.

## 제품·구조·배포

| 요구와 출처 | 현재 구현·근거 | 남은 범위 |
| --- | --- | --- |
| 독립 Core·Controller·Endpoint — 원안 1·3·4장 | Python Core, React/TypeScript 공통 Controller, Electron/Kotlin 플랫폼 어댑터. [구조](platform-architecture.ko.md), `core/api.py`, `controller/src/api/client.ts` | 독립 Endpoint Agent·Zone Manager·서버 DSP. 앱 출력 임대는 독립 Endpoint 완료가 아님 |
| OS 공통 화면·업무 로직 — 원안 11.2, 사용자 재확인 | 같은 Controller를 웹·Windows·Linux·Android에 포함. 0.3.90의 공통13개 파일 일치 확인. Kotlin은 저장·서비스·미디어·권한 어댑터. [패키지 경계](player-optimization.ko.md) | macOS/iOS 패키지·출력 어댑터, 전체 접근성·해상도·실기기 흐름 |
| 독립 서버와 범용 플레이어 — 사용자 추가 요구 | Core 연결, **Core 없이 Navidrome/OpenSubsonic 직접 연결**, 데스크톱 독립 파일. Core도 다른 플레이어용 `/rest` 제공. `controller/src/api/musicProvider.ts`, `core/subsonic.py`; [독립 구현](independent-player.ko.md) | 여러 서버 혼합 단일 큐·추가 공급자. Go 전환은 승인되어 앨범 조회/요약 후보를 검증 중. 운영 Python·내장 Core 교체는 미완료([현황](go-server-migration.ko.md)) |
| 데이터 소유권·원본 보존 — 원안 3.2·12장 | NAS 읽기 전용, Core UUID·관계·수동 수정·사용자 상태. 공유 세션은 Core, 직접/오프라인 큐는 공통 플레이어 소유. `core/models.py`, `controller/src/api/playerStore.ts` | 신규 동기화·메타데이터·출력에도 소유권·출처·충돌 정책 적용 |
| Navidrome 병행·조건부 대체 — 원안 3·14.8·16장 | 설치 Core와 운영 DB 복사본의 네트워크 격리 시험에서 기본 탐색·재생·목록·기록·변환, 기본 공급자 요청 0건. [서버 독립](server-independence.ko.md) | Navidrome 유지. AudioMuse는 Navidrome 경유. 최종 이관·기존 앱 호환·일상 사용·롤백 후 대체 판단 |
| 개인 정보 없는 배포·첫 실행 등록 | Core/OpenSubsonic/파일 연결, 계정별 암호화 저장·복구·전환. `platforms/desktop/connections.cjs`; [연결](connection-and-layout.ko.md), [설정 보존](connection-persistence.ko.md) | 신규 공급자/OS 설정 이행·실사용. 개인 주소·키·DB·원시 운영 자료는 배포에서 제외 |
| 버전·GitHub·라이선스 — 사용자 배포 요구 | **비공개 `kimwoo666/Music-Core`에 GitHub Release 배포**. 0.3.83부터 Git 이력, 기준0.3.89 Core·Windows·Linux·Android와 SHA-256. GPL-3.0-or-later, MusicBee bridge MIT. [배포](releases.ko.md), `VERSION` | 공개 저장소 전환은 승인 요구가 아님. 전체 플랫폼 일상 사용·재현 빌드·업데이트 UX 완료와 구분 |
| 소스 비교·설명서·정리 — 사용자 기준 | 고정 소스/적용 이유는 [참고 검토](reference-review.ko.md). 설치/연결 유지/구버전 정리는 `scripts/install_windows_release.py`, `scripts/cleanup_artifacts.py`. 사용법 변경은 canonical 로컬 운영 문서 문서도 유지 | 큰 신규 기능은 성숙 구현의 실패/복구 경로를 먼저 비교. 감사에 비공개 계정 노트/원시 운영 파일·비밀을 복제하지 않음 |

## 라이브러리·관계·메타데이터

| 요구와 출처 | 현재 구현·근거 | 남은 범위 |
| --- | --- | --- |
| 발견·태그·오디오 정보·UUID — 원안 5장 | Mutagen, FileAsset/ReleaseTrack/Recording/Release 분리, 해시·경로·크기·mtime·ProviderMapping. `core/scanner.py`, `core/models.py`; [기초](milestone-1.ko.md) | Chromaprint/AcoustID 보조 식별, 모호한 녹음/파일 후보 매칭 |
| 증분·예약·NAS 누락 보호 — 원안 5.4·5.5·13.3 | 작업 큐·예약 스캔·변경 후보, 정상 완료 때만 누락 반영, 실패/마운트 장애의 삭제 오인 보호. `core/jobs.py`, `core/scan_staging.py` | 실시간 파일 감시, 실제 NAS 장시간 단절/복귀, 10만 곡 최초 전체 스캔·다중 사용자/분석 동시 부하 |
| 여러 디스크·중복·판본 — 원안 2·5·6장 | 검증된 태그/폴더/해시 조건으로 디스크/정확한 복사본 그룹화, 원본·곡 ID·기록 보존, 모호한 판본·상태 충돌 유지. `core/album_groups.py`; [0.3.80](album-grouping.ko.md) | **ReleaseGroup·edition/리마스터/음질별 판본**, 같은 Recording의 다른 발매, 수동 병합·분리·되돌리기. 폴더 그룹화는 전체 판본 기능이 아님 |
| 참여자·역할·별칭 — 원안 6장 | Artist/TrackArtist·명시 MBID/구조화 태그, 참여 앨범/곡·별칭/공동 참여자 이동, 수동 수정·파일 태그 복원. `core/artists.py`, `core/artist_routes.py`; [아티스트](artist-entities.ko.md), [0.3.78](artist-info-resolution.ko.md) | 그룹 구성원·악기·프로듀서/엔지니어 전체 관계, 역할별 필터·보유 태그 확대 검증 |
| 작품·녹음·연주·악장·레이블 — 원안 5.2·6·11장 | Recording/ReleaseTrack 분리, 작곡가·레이블 태그/규칙. `core/models.py`, `core/rules.py` | Work/Composition·Performance, 트랙→작품→다른 녹음·작품 상세·레이블 개체 탐색. 고급 클래식은 실제 필요에 따른 후속 |
| 외부 보강·출처·승인 — 원안 6.2·6.3, 추가안 11·12·16장 | MBID 아티스트의 명시 MusicBrainz/Wikipedia 소개·사진, 속도/크기 제한·24시간 캐시·실패 보존. 수동 참여자/태그 별도 보존. `core/artist_details.py`; [범위](artist-info-resolution.ko.md) | beets 비교에 기반한 **앨범/녹음/작품 후보·신뢰도·원본/제안 비교·승인·병합/분리/되돌리기**, Cover Art Archive 등. 소개 조회는 전체 매칭 완료가 아님 |
| 검색·복합 탐색·다국어 — 원안 6.4·11·15장 | 제목/아티스트/앨범·참여자/별칭, 장르·작곡가·레이블 스마트 필드, 규칙 NFKC/casefold·경로 NFC. `core/catalog_index.py`, `core/catalog_sql.py` | 작품·판본·레이블 개체 전체 검색, 실제 한글/일본어/영문 전체 흐름·정렬/미매칭. 일부 규칙은 전체 후보 메모리 평가 |
| 앨범·아티스트·폴더·재생 UI — 원안 11장, 사용자 요구 | 디스크 스택/격자/목록·크기·평점/좋아요·수동 커버·Next/Play/Last·선택 창·아티스트 보기·공통 지연 폴더 트리·지금 재생 3배치/미니. `controller/src/AlbumBrowser.tsx`, `controller/src/FolderBrowser.tsx`; [앨범](album-quick-actions.ko.md), [폴더](folder-browser.ko.md), [배치](player-scenes.ko.md) | 작품·판본·DSP·Zone 화면은 기능과 함께 구현. 휴대폰 확인은 보류이며 PC 390px 확인과 구분 |

## 목록·사용자 상태·스마트 규칙

| 요구와 출처 | 현재 구현·근거 | 남은 범위 |
| --- | --- | --- |
| 일반 목록·순서·중복·충돌 — 원안 8·12장 | 편집·추가/제거·다음 삽입, CAS·영수증·재전송, 직접 공급자 일반 목록. `core/api.py`, `controller/src/api/directApi.ts`; [큐 동작](queue-actions.ko.md) | 표준 API에는 모든 서버 공통 CAS가 없으므로 공급자별 동시 편집 계약 한계 |
| M3U 교환·이관 — 원안 4.1·16장 | 경로/인코딩 미리보기·수동 연결·중복/순서·스마트 결과 내보내기, 2MiB/5,000항목·Android SAF 문서 I/O. `core/playlist_files.py`; [M3U](playlist-files.ko.md) | 파일 자동 감시·양방향 자동 동기화·MusicBee 스마트 정의 변환·최신 Android 문서 제공자 실기기 |
| 중첩 규칙·저장 필터·스마트 목록 — 추가안 1·16장 | 8단계/100노드, 지원 필드·정렬·기간·이력·태그·프리셋. 독립 플레이어에도 공통 TypeScript 기기 규칙/목록. **0.3.89 공통 Controller에서 결측 UNKNOWN·날짜 경계·Unicode15.1 full casefold를 Core와 정합**, 관련 236개 검사 통과([근거](local-rule-parity.ko.md)). `core/rules.py`, `controller/src/api/localRules.ts`; [필터](filter-presets.ko.md) | 모든 메타데이터/음향 속성이 현재 지원 필드는 아님. 휴대폰·구형 WebView의 전체 사용자 흐름 확인은 별도이며 0.3.88 릴리스에 이미 포함된 것으로 표시하지 않음 |
| 임의·다중값 태그·수정 우선 — 추가안 4·16장 | Recording/사용자 UserTags·기기 계정별 태그, 외부 값과 분리. `core/models.py`, `controller/src/api/playerStore.ts` | 계산/virtual 태그·일괄 표준 파일 태그 편집. 원본 쓰기를 읽기 전용 정책에 임의 추가하지 않음 |
| 좋아요·반별점·청취 이력 — 원안 12장 | 0.5점/해제·Core override·이벤트 ID/누적 청취·중복 방지, 직접 Android SQLite journal/outbox·WorkManager. `core/playback_events.py`; [이력](offline-history.ko.md), [독립](independent-player.ko.md) | 실제 절전/강제 종료/복귀 장기 보존·외부 Bridge 순환 통합 검증. 스트림 요청은 청취 완료가 아님 |
| MusicBee/Navidrome 기록 — 원안 12·16장 | Windows MusicBee 공개 API 도우미/XML/CSV, Navidrome 개인 상태·누적 횟수/시각, ID/경로 매칭·미리보기·명시 적용·중복 방지. `core/state_imports.py`, `platforms/musicbee/HistoryPlugin.cs`; [이관](state-imports.ko.md) | .mbl 직접 해석·전체 과거 이벤트·MusicBee 스마트 정의·자동 양방향 없음. 실제 API 읽기 확인은 운영 사용자에게 테스트 적용했다는 뜻이 아님 |
| 목록 유형·온라인/오프라인 소유권 — 추가안 8장 | STATIC/SMART와 SourcePlaylistLink, 단회 사본·선택 원본→Core 자동 갱신·Core 편집 때 중지/보존·연결 해제 후 사본 유지. `core/source_playlist_sync.py`; [원격 목록](remote-sources.ko.md) | IMPORTED_READONLY/EXTERNAL_SYNCED 전체 정책·Core→외부 쓰기/양방향 충돌. 운영 공급자 0개이므로 장시간 운영 갱신 미검증. 직접 서버 쓰기와 Core 공급자 동기화 구분 |

## 추천·발견

| 요구와 출처 | 현재 구현·근거 | 남은 범위 |
| --- | --- | --- |
| AudioMuse 후보·ID·권한·실패 — 원안 7장 | Navidrome 경유 음향 추천·Core ID 매핑·접근 가능/가용 곡 필터·실패 경고, 기본 기능 분리. `core/providers.py`, `core/discovery.py`; [추천](discovery.ko.md), [독립](server-independence.ko.md) | 독립 AudioMuse 공급자·실제 분석 준비율/미분석/실패 자료·추천 취향 평가 |
| Smart Radio·AutoDJ·다양성 — 추가안 2·10·16장 | 후보→규칙→최근 곡/아티스트/앨범 간격→큐, 고정/현재/큐끝 기준·자연 종료 대기/보충·재전송·큐 변경 보호. `core/autodj.py`; [AutoDJ](autodj-continuation.ko.md) | 8시간 자동 이어 듣기·오프라인 AutoDJ·동일 Recording/다른 인코딩 전체 제외·관계 기반 추천 이유 |
| Mixer·비율·소스별 규칙 — 추가안 3·10·16장 | 최대 16소스·필터·다양성·저장 recipe·버전·누적 추가 수로 소량 보충 반올림 편향 방지. `core/mix_balance.py`; [비중](mix-balance.ko.md) | 실제 없는 분석 BPM/보컬확률 등 조건·직접 플레이어/오프라인 전체 recipe/AutoDJ 동등성 |
| 믹스·유사 앨범/아티스트·혼합 추천 — 원안 7.3, 추가안 9·10장 | 홈 트랙/앨범/연대 믹스·좋아요/고평점·곡 중심 음향 후보, 직접 공급자 reservoir sampling. `controller/src/homeMix.ts`; [홈](home-mixes.ko.md) | 유사 앨범/아티스트·그래프 후보·ListenBrainz/음향/관계/이력 혼합 점수. 후반 기능은 필요/청취 평가 후, 임의 가중치 미확정 |

## 재생·전송·오프라인·출력

| 요구와 출처 | 현재 구현·근거 | 남은 범위 |
| --- | --- | --- |
| Core 공유 세션·큐·복구 — 원안 8.1·14.3 | 영속/중복 occurrence·동시 명령·영수증·출력 임대/만료·재시작 일시정지·다중 Controller. `core/playback.py`, `core/prepared.py`; [세션](playback-sessions.ko.md), [복구](playback-recovery.ko.md) | 독립 출력 등록·Controller 종료 후 서버 Endpoint 재생·전체 절전/재연결. 표준 저장 큐는 공유 세션과 별개 |
| 큰 큐/목록·메모리 — 사용자 성능 요구 | Core 큐20,000·직접 큐/목록5,000, revision/제어 분리·압축·100행·timeline 재사용·참조 정리. `core/queue_catalog.py`, `core/playback_compression.py`; [큐](queue-sync.ko.md), [메모리](player-optimization.ko.md) | 최초/편집 후 전체 DB/JSON/보관 O(n), diff/서버 페이지 큐·큰 라이브러리/장시간. 로컬 Core/Linux 목표 미달 |
| 반복·셔플·탐색·재생 도구 | 반복/셔플·랜덤 범위·큐 드래그·1단계 되돌리기·속도/타이머/이전 버튼·커버/가사. `controller/src/playback/BrowserPlaybackTools.ts`; [도구](lyrics-and-playback-tools.ko.md), [선호](playback-preferences.ko.md) | 모든 코덱/출력 복구·장시간·독립 피치·크로스페이드 검증 경로 |
| NAS/원격 원본·변환·Range — 원안 8.2·8.3 | 직접 NAS/등록 OpenSubsonic·FFmpeg MP3/FLAC·캐시·HEAD/Range·정책, 플레이어 직접 서버 요청도 별도 존재. `core/transcode.py`, `core/remote_media.py`; [품질](stream-quality.ko.md), [원격](remote-sources.ko.md) | 같은 크기/메타데이터 음원 교체 즉시 감지 불가(최대30일 재확인), 먼 seek/컨테이너 임시 저장·WAN/장시간/다중 스트림 |
| Gapless·경계·탐색 버퍼 — 원안 8.3·15장 | Core 다음 곡 승인·Android Media3 준비/자연 전환/복구, 동일 WAV sink PCM 순서 검사. `core/prepared.py`; [사전 준비](prepared-playback.ko.md) | 실제 AudioTrack/DAC·MP3/AAC delay/padding·다른 sample rate/채널·Bluetooth/USB·모든 OS gapless. AutoDJ 끝 대기는 gapless 아님 |
| Permanent·스마트 보관·완료본 — 추가안 6·7·16장 | 원본/Range 재개·크기/SHA·공유 보호·한도·WorkManager·스마트 자동 갱신·이전 완료본 유지. `core/offline.py`, `platforms/android/app/src/main/java/org/musiccore/android/OfflineSync.kt`; [보관](offline.ko.md), [완료본](offline-snapshots.ko.md) | 실기기 절전/공간/파일/네트워크. Core 스마트 조건은 연결 후 평가하며 **오프라인 재평가 엔진 없음**. 직접 플레이어 기기 규칙과 구분 |
| Playback/Rolling·자동 규칙·오프라인 품질 — 추가안 6·16장 | Android Media3 임시 LRU/다음곡 준비·영구 보관 분리, 데스크톱 직접 원본 저장/한도/부분 정리. `platforms/android/app/src/main/java/org/musiccore/android/PlaybackCache.kt`, `platforms/desktop/direct-media.cjs`; [캐시](stream-cache.ko.md) | **좋아요/아티스트/장르 자동 규칙·공급자 공통 permanent/rolling 정책·오프라인 트랜스코딩 품질 선택**. 원본 보관으로 전체 요구 완료 표시하지 않음 |
| 오프라인 편집·충돌·이력·재개 — 원안 12, 추가안 7·8 | 일반/스마트 정의·고정 outbox·충돌 비교/선택·스마트 사본·반별점/이력·순서/중복/위치/셔플 복원. `core/offline_playlists.py`; [스마트](offline-smart.ko.md), [이력](offline-history.ko.md) | 실제 강제 종료/절전/재부팅/복귀·시스템 재개 버튼/차량. 자동 병합 없음, 앱 데이터 삭제 후 미전송 자료 보존 아님 |
| 독립 Endpoint·PlayerProvider — 원안 9, 추가안 13·16 | 앱/브라우저 출력 어댑터·ID·임대·OS 보고. `controller/src/playback/BrowserEndpoint.ts`, `platforms/desktop/outputs.cjs` | **별도 Agent·등록/페어링·LAN 발견·형식 협상·heartbeat·buffer/error/latency·음량/음소거·절전/DAC 복구**, Snapcast/Native Provider. Chromecast/AirPlay/UPnP 후속 대상 확정 |
| Signal Path — 원안 9.1·14.4·15 | 소스→Core 전송/변환→플레이어 PCM→관측 OS, 설정/보고/미확인 구분. Windows 앱 WASAPI·Linux PipeWire/PulseAudio·Android routedDevice/PCM·조건부 Bluetooth. `core/stream_quality.py`, `platforms/desktop/outputs.cjs`; [출력](native-output.ko.md), [Linux 최신](linux-player.ko.md) | 서버 DSP/Endpoint 실제 처리 통합·불일치·Bluetooth 실전송 kbps·최종 DAC bit-perfect. 파일 해시/제품명으로 최종 출력 추정하지 않음 |
| DSP·프로필·원본 모드 — 원안 8.4·14.4 | **기본 기기 EQ 존재**: Web Audio peaking/headroom·지원 Android audio session 효과/장치 밴드/설정. `controller/src/playback/equalizer.ts`, `platforms/android/app/src/main/java/org/musiccore/android/PlaybackEqualizer.kt`. 실제 Windows EQ 출력 신호 확인([0.3.76](player-optimization.ko.md)) | **서버 FFmpeg/CamillaDSP·Preamp/PEQ·FIR·Crossfeed·채널 믹서·ReplayGain track/album·출력 비트 깊이·장치 프로필 import/export**, 실측 주파수/게인/채널/클리핑·안전 전환. 태그 읽기는 ReplayGain 적용 아님 |
| 멀티룸·그룹·독립 세션 — 원안 10·14.5, 추가안 13·16 | Core에 Snapcast 그룹/동기 파이프라인 없음. 기존 외부 Music Assistant/Snapcast는 Core 구현 근거 아님 | Provider·그룹/권한·세션/스트림·개별 음량/음소거, 실제 두 출력의 전환/단절/복귀·시간차/장시간 drift. 첫 그룹 공통 DSP, 출력별 DSP는 조건부 후반 |

## 플랫폼·운영·출시 검증

| 요구와 출처 | 현재 구현·근거 | 남은 범위 |
| --- | --- | --- |
| Android·백그라운드·잠금/Bluetooth/Auto | 공통 APK·Media3 서비스/MediaSession/MediaLibrary·WorkManager/SQLite·직접 journal. 초기 휴대폰 화면/원본 일부 확인, 최신 관련 JVM/Robolectric/빌드. [독립](independent-player.ko.md), [초기 기기](android-verification.ko.md), [0.3.88](android-player-retention.ko.md) | **사용자 휴대폰 검사 보류**. 최신 설치·잠금/알림/헤드셋·절전/복귀·장시간·직접 Android Auto/차량·메모리/배터리/DAC |
| Windows·로컬 Core·설정 유지 | 0.3.88 설치·연결2개·파일 해시·실재생 신호·pause/seek·독립 파일·선택 frozen Core·출력/미니/작업표시줄. [최신](player-optimization.ko.md), [미니](taskbar-mini-player.ko.md) | WASAPI 독점/ASIO·물리 DAC·장시간/큰 라이브러리/장치 교체. 단기 표본은 전체 사용자 성능 보장 아님 |
| Linux/Raspberry Pi·macOS/iOS — 원안 9.3·11.2·14.6 | **Linux x86_64 portable 존재, 0.3.89 배포본에 Linux 네이티브 로컬 Core 포함**. glibc 2.38 이상 필요. 실행 확인은 Ubuntu24.04 / WSLg로 제한하며 독립 파일과 로컬 Core의 최신 범위·측정은 [플레이어 보고서](player-optimization.ko.md)에 구분. [초기 Linux](linux-player.ko.md), [설명서](../platforms/desktop/linux/README.md) | **FFmpeg는 별도 설치해야 변환 가능**. 물리 DAC·다른 배포판/네이티브 Wayland/Bluetooth·원격 장시간·Pi Endpoint·macOS/iOS. MPRIS/독점 ALSA/AppImage/deb 없음 |
| 다른 저장소 — 추가안 5, 사용자 범용 요구 | Core/OpenSubsonic 직접·Windows/Linux 파일. `platforms/desktop/local-files.cjs`, `controller/src/api/musicProvider.ts` | Android 독립 로컬/SAF 음악·SMB/WebDAV·Plex/Jellyfin/Emby/Kodi/cloud. 공급자 철학을 모든 예시 서비스 동시 출시 약속으로 확대하지 않음 |
| 표준 API·기존 앱·자동화 — 원안 12·16, 추가안14 | Core `/rest` 탐색/미디어/일반 목록/좋아요/정수별점/scrobble/사용자 저장 큐, Feishin1.17 운영 탐색/원본 확인, 확장 `/api` 분리. [지원](opensubsonic.ko.md), `core/subsonic.py` | 모든 앱/표준 endpoint/extension·외부 scrobbler/Bridge/자동화/기기는 미완료 또는 대상/실제 호출 확인 필요 |
| 인증·권한·폐기·경로·로그 — 원안12.3·13.4·15 | 사용자 라이브러리/세션/목록·토큰 폐기·티켓·경로·오류 비밀 제거·암호화 계정. `core/access.py`; [접속](trusted-access.ko.md), [표준](opensubsonic.ko.md) | Endpoint 페어링·신규 공급자/동기화 권한·출시 종합 보안. 일반 사용자 표준 MD5 token 미지원(API키/HTTPS u/p) |
| 백업·복원·마이그레이션·업데이트 — 원안13.4·15·16 | 마이그레이션·운영 DB 복사본/행 지문/API·백업 timer·실패 복구·Windows 설정 유지. `deploy/backup.sh`, `deploy/verify-backup.py`; [개발](development.ko.md) | VM 소실 후 새 환경 DB/설정/매핑/서비스/NAS 복구 훈련·실제 NAS/DAC/절전 복귀. DB 복사본은 전체 복구 훈련 아님 |
| 출시 품질 — 원안15 | 원본/Range/SHA·권한/명령/전환·일부 sink PCM/OS 관측/실패·재전송 근거. [기본](music-basics.ko.md), [성능](performance.ko.md), [참고](reference-review.ko.md) | **대표 8시간 연속 재생**, 실제 검색/오인식 교정·추천 청취·DSP 신호·두 출력 drift·새 환경 복구·대규모/다중 사용자. 개별 통과는 전체 출시 기준 아님 |

### 자원 측정 근거와 사용자 목표

아래는 0.3.88까지의 확정된 비교 표본이다. **0.3.89 설치본의 최신 Windows·Linux 측정과 환경은 [플레이어 보고서](player-optimization.ko.md)에 기록**하며, Linux 네이티브 Core 포함 여부와 WSLg 조건을 구분한다. 이전 표본을 새 패키지 측정값으로 바꾸어 표기하지 않는다.

| 실제 범위 | USS / RSS 합계 / 한 코어 CPU | 판정 경계 |
| --- | ---: | --- |
| Windows0.3.88 독립 파일·엔진 포함 설치본40초 | **109.97 / 597.71MiB / 3.13%** | 해당 표본 USS150/140/130MiB·RSS600MiB 충족. USS100MiB·RSS550/400/300MiB 미달 |
| Windows0.3.88 앱+frozen 로컬 Core 설치본40초 | **195.38 / 703.85MiB / 4.39%** | Core 포함 USS150MiB·RSS600MiB 미달 |
| Linux0.3.87 WSLg llvmpipe 재생 중 한 시점 | **257.65 / 769.64MiB / 새 CPU 미측정** | 스냅샷, Windows 중앙값/네이티브 GPU/물리 DAC와 다른 조건. Linux 목표 미달 |
| Android0.3.89 | **휴대폰 미측정·사용자 요청 보류** | PC 검사/버퍼 할당 상한/빌드는 실기기 목표 달성 근거 아님 |

Windows는 같은 생성180초 96kHz/24bit stereo FLAC·960px 커버·1240×822창·모든 곡 화면, 30초 예열 후40초다. 자식 엔진을 포함하며 메모리는 중앙값, CPU는 한 코어=100% 평균. 두 모드는 각 한 번, 작은 차이를 코드 개선율로 확정하지 않는다. RSS 합계에 공유 페이지 중복이 있다. 큰 실제 라이브러리/장시간/Android 배터리는 남아 있다. 서버 과거 수치/타 제품 표는 [성능](performance.ko.md), 설치본 표본/원인 분해는 [플레이어](player-optimization.ko.md)에 보존하며 좋은 후보값으로 설치본을 대체하지 않는다.

## 다음 개발과 완료 판정

현재 사용자 우선순위인 **메모리·CPU·재생 안정성**을 먼저 진행한다. 큐/커버/응답 사본·참조 수명과 Core/Linux 원인을 비교하고 영향받는 검사와 같은 조건 실재생으로 판단한다. 음질·기능·샌드박스 축소나 RSS trim으로 목표 달성을 표시하지 않는다. 휴대폰 보류에 의존하지 않고 별도로 진행할 의미 있는 간격은 다음 순서다.

1. **음악 관계·판본·메타데이터 교정**: Work/ReleaseGroup/edition·출처·후보 승인·병합/분리/되돌리기를 beets 등 성숙 흐름과 비교해 Core/공통 화면에 구현한다. 현재 소개/폴더 그룹화보다 큰 원안 요구다.
2. **캐시 자동 규칙·오프라인 품질**: 좋아요/아티스트/장르·스마트 보관, permanent/rolling·변환 품질/revision·원본 보호/공간/취소/재개를 공통 공급자 계약으로 구현한다. 최종 휴대폰 확인을 보류로 유지하고 공통 코드/파일 어댑터 개발은 진행할 수 있다.

3. **독립 Endpoint·관측/복구**: Core 세션과 별도 Agent 등록·페어링·heartbeat·형식/버퍼 보고·Controller 종료 뒤 재생을 기존 PlayerProvider/재생 엔진과 비교해 구현한다.

이어서 서버 DSP→Snapcast 멀티룸도 동일 목표의 필수 남은 단계다. 기존 엔진을 비교·재사용하며 실제 처리/출력/복구가 없는 메뉴로 완료 표시하지 않는다. 새 의존성·장비·외부 서버 변경은 실제 필요와 기존 승인 범위를 확인한다.

원안 단계0의 Snapcast 실제 출력/필터, 단계2의 작품/판본/보강, 단계3의 독립 Endpoint, 단계4의 서버 DSP, 단계5의 멀티룸, 단계6의 일상 사용/복구 기준은 아직 모두 충족되지 않았다. 표준 API·독립 플레이어·GitHub 릴리스가 있어도 생략하지 않는다. 구현→실패/재전송→해당 API/앱→패키지/배포→사용법→필요한 실기기의 근거를 따로 남긴다.

## 제외·조건부 범위

유료 스트리밍 서비스의 비공개 통합, Roon 독점 메타데이터/리뷰/청취 DB 복제, RAAT 호환/모든 Roon Ready 장치는 제외한다. 유료 서비스·장비 구매를 필수 조건으로 추가하지 않는다.

자체 Transport·그룹 내 출력별 DSP·고해상도/멀티채널/DSD·고급 클래식·외부 장치/자동화는 원안의 실제 필요에 따른 후속/조건부 범위를 유지한다. 자체 OpenSubsonic 서버·Android/오프라인은 후속이었으나 **사용자 추가 요구로 이미 구현을 진행한 범위**이므로 전부 미구현 조건부로 표시하지 않는다. **Navidrome 최종 대체·서비스 정지는 별도 재판단·이관/호환/롤백 검증 대상**이다.
