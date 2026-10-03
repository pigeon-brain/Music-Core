from pathlib import Path
from html import escape
from product_content import enrich, feature_directory
from home_page import build_home

ROOT = Path(__file__).parent / 'dist'

def header(active):
    links = [('player','플레이어'),('server','서버'),('features','전체 기능'),('docs/index','사용 설명서')]
    nav = ''.join(f'<a href="{slug}.html"'+(' aria-current="page"' if slug == active else '')+f'>{label}</a>' for slug,label in links)
    return f'''<header class="site-header"><div class="header-inner"><a class="site-brand" href="index.html" aria-label="Music Core 홈"><span class="record-mark" aria-hidden="true"></span>Music Core</a><button class="site-menu-toggle" aria-expanded="false" aria-controls="site-navigation" aria-label="메뉴 열기"><span></span><span></span></button><nav id="site-navigation" aria-label="주 메뉴">{nav}<a class="nav-install" href="docs/start.html">설치 방법</a></nav></div></header>'''

def image(kind, caption, eager=False):
    title = '앨범 목록' if kind == 'albums' else '지금 재생'
    return f'''<figure class="app-capture"><button data-zoom="assets/{kind}.png" data-title="Music Core · {title}" aria-label="{title} 실제 화면 확대"><img src="assets/{kind}.png" alt="Music Core Windows 앱의 실제 {title} 화면" width="1550" height="{'1058' if kind=='albums' else '1027'}" {'fetchpriority="high"' if eager else 'loading="lazy"'}></button><figcaption><span>{caption}</span><span>확대 보기 ↗</span></figcaption></figure>'''

def link(url, text, cls='text-link'):
    return f'<a class="{cls}" href="{url}">{text}</a>'

def footer():
    return '''<footer class="site-footer"><div class="footer-main"><a class="site-brand" href="index.html"><span class="record-mark" aria-hidden="true"></span>Music Core</a><div><span>제품</span><a href="player.html">플레이어</a><a href="server.html">서버</a></div><div><span>사용 안내</span><a href="docs/start.html">설치와 첫 실행</a><a href="docs/connect.html">저장소 연결</a><a href="docs/import.html">기존 기록 가져오기</a></div><div><span>지원</span><a href="docs/troubleshooting.html">문제 해결</a><a href="docs/backup.html">백업과 업데이트</a><a href="docs/support.html">지원 범위</a></div></div><div class="footer-bottom"><span>GPL-3.0-or-later</span><span>0.3.69 · 개발 미리보기</span></div></footer>'''

def render(slug,title,description,content):
    content = enrich(slug, content)
    markup=f'''<!doctype html>
<html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{title}</title><meta name="description" content="{escape(description)}"><link rel="icon" href="favicon.svg"><link rel="stylesheet" href="marketing.css"><link rel="stylesheet" href="art-direction.css"><script defer src="site.js"></script></head>
<body class="marketing page-{slug}"><a class="skip" href="#main">본문으로 이동</a>{header(slug)}<main id="main">{content}</main>{footer()}<dialog id="image-dialog"><div class="dialog-bar"><strong id="image-title"></strong><button data-close aria-label="확대 화면 닫기">닫기 ×</button></div><img id="expanded-image" alt=""></dialog></body></html>'''
    (ROOT/f'{slug}.html').write_text(markup,encoding='utf-8')

home = build_home(image, link)
render('index','Music Core — 음악 서버와 플레이어','Music Core 음악 플레이어와 서버. 실제 화면, 연결 방법, 청취 기록 가져오기와 사용 문서.',home)

player=f'''
<section class="player-hero container"><div class="hero-copy"><span class="section-label">Music Core Player</span><h1>플레이어</h1><p class="hero-lead">앨범, 재생 큐, 가사를<br>한 화면에서.</p><p>현재 앨범의 곡을 바로 고르고,<br>좋아요와 별점을 남깁니다.</p><div class="actions">{link('docs/connect.html','플레이어 연결하기','solid-button')}</div><div class="platform-inline">Windows <span>·</span> Android <span>·</span> Web</div></div><div class="player-hero-media">{image('player','지금 재생 · 실제 Windows 앱 화면',True)}</div></section>
<section class="feature-row container"><div class="feature-visual">{image('albums','앨범 목록 · 실제 Windows 앱 화면')}</div><div class="feature-copy"><span class="section-label">라이브러리</span><h2>커버로 둘러보고,<br>조건으로 찾습니다.</h2><p>커버 그리드, 목록, 촘촘한 보기 중에서 고릅니다. 랜덤 앨범에서도 아티스트와 장르를 선택해 표시할 범위를 좁힐 수 있습니다.</p><ul class="feature-list"><li>앨범·아티스트별 탐색과 재생</li><li>페이지당 표시 개수와 정렬 선택</li><li>여러 곡 선택 후 큐·목록에 추가</li></ul>{link('docs/library.html','탐색과 필터 사용법')}</div></section>
<section class="playback-section"><div class="container"><div class="section-intro horizontal"><div><span class="section-label">재생</span><h2>재생 중에 필요한 조작.</h2></div>{link('docs/playback.html','재생 설정 전체 보기')}</div><div class="three-columns"><article><span class="feature-number">01</span><h3>앨범과 재생 큐</h3><p>현재 앨범의 곡을 선택하고, 큐 순서는 드래그로 정리합니다. 반복·셔플과 이전 곡 버튼 동작도 설정합니다.</p></article><article><span class="feature-number">02</span><h3>가사와 청취 도구</h3><p>시간 정보가 있는 가사는 해당 줄로 이동합니다. 가사 시간 보정, 재생 속도와 취침 타이머를 사용할 수 있습니다.</p></article><article><span class="feature-number">03</span><h3>좋아요와 스마트 목록</h3><p>좋아요, 0.5점 별점, 청취 기록을 남깁니다. 장르·연도·사용자 태그 등의 조건을 조합해 목록을 만듭니다.</p>{link('docs/playlists.html','스마트 목록 규칙')}</article></div></div></section>
<section class="quality-section container"><div class="feature-copy"><span class="section-label">전송과 보관</span><h2>원본 재생.<br>연결별 전송 상한.</h2><p>Core에서는 원본을 보내거나 네트워크에 맞는 변환 상한을 설정합니다. 신호 경로에서 이번 재생에 적용된 전송 형식과 조회 가능한 출력 정보를 확인합니다.</p>{link('docs/quality.html','전송 품질과 신호 경로')}</div><div class="quality-notes"><article><h3>연결별 정책</h3><p>모바일·종량제, Wi-Fi·비종량제, Bluetooth의 상한을 따로 설정합니다. 직접 연결은 해당 서버의 변환 설정에도 영향을 받습니다.</p></article><article><h3>Android 오프라인</h3><p>보관할 곡과 목록을 선택하고 저장 용량을 관리합니다. 영구 보관과 임시 재생 캐시는 별도로 취급합니다.</p>{link('docs/offline.html','오프라인 지원 조건')}</article></div></section>
<section class="next-page container"><div><span class="section-label">연결 방식</span><h2>기존 서버 또는 Music Core.</h2><p>Navidrome·OpenSubsonic에 직접 연결할 수 있습니다.</p></div>{link('server.html','서버 구성 보기','solid-button')}</section>'''
render('player','플레이어 — Music Core','실제 Music Core 재생 화면과 앨범 탐색, 가사, 재생 큐, 전송 품질과 오프라인 기능.',player)

server=f'''
<section class="server-hero"><div class="container server-hero-inner"><div class="hero-copy"><span class="section-label">Music Core Server</span><h1>서버</h1><p class="hero-lead">음악 폴더에서<br>플레이어까지.</p><p>라이브러리를 스캔하고 기록을 보관합니다.<br>재생 요청에 따라 원본 또는 변환 음원을 전송합니다.</p>{link('docs/server.html','Linux 서버 운영 안내','solid-button')}</div><div class="server-map" aria-label="음악 폴더에서 Core 서버를 거쳐 Windows Android 웹 플레이어로 전송"><div class="map-source"><span class="folder-icon" aria-hidden="true"></span><strong>음악 폴더</strong><small>서버에서 접근할 수 있는 경로</small></div><div class="map-line" aria-hidden="true"></div><div class="map-core"><span class="record-mark" aria-hidden="true"></span><strong>Music Core</strong><small>스캔 · 기록 · 변환 · 재생 세션</small></div><div class="map-line" aria-hidden="true"></div><div class="map-clients"><span>Windows</span><span>Android</span><span>Web</span></div></div></div></section>
<section class="server-features container"><div class="section-intro"><span class="section-label">서버의 역할</span><h2>라이브러리와 재생을 관리합니다.</h2></div><div class="three-columns"><article><span class="feature-number">01</span><h3>저장소와 스캔</h3><p>음악 폴더를 등록하고 메타데이터를 읽습니다. 저장소별 경로, 마지막 스캔 시각과 스캔 결과를 확인할 수 있습니다.</p>{link('docs/connect.html','저장소 연결')}</article><article><span class="feature-number">02</span><h3>원본·실시간 변환</h3><p>전송 정책에 따라 원본을 보내거나 FFmpeg로 변환합니다. 캐시 한도와 동시 변환 작업 수를 운영 환경에 맞게 설정합니다.</p>{link('docs/server.html','변환과 캐시 설정')}</article><article><span class="feature-number">03</span><h3>기록과 세션</h3><p>좋아요·별점·청취 이력과 재생목록을 보관합니다. Core 공유 재생 세션에서는 서버가 큐와 세션 상태를 관리합니다.</p>{link('docs/playback.html','재생 큐와 세션')}</article></div></section>
<section class="connection-section"><div class="container"><div class="section-intro"><span class="section-label">구성 선택</span><h2>지금 사용하는 환경에 연결합니다.</h2><p>기존 Navidrome, 자체 서버, PC 음악 폴더에 따라 구성이 달라집니다.</p></div><div class="connection-options"><article><span class="option-index">A</span><h3>기존 Navidrome</h3><p>플레이어에 서버 주소와 계정을 등록합니다. 기존 서버가 라이브러리와 음원을 제공하며, 플레이어는 로컬 큐를 관리합니다.</p><div class="route-inline"><span>Navidrome</span><i>→</i><span>플레이어</span></div>{link('docs/connect.html#direct','직접 연결 방법')}</article><article><span class="option-index">B</span><h3>자체 Core 서버</h3><p>Linux 서버에서 Core를 운영하고 음악 폴더를 등록합니다. 여러 플레이어가 같은 Core의 라이브러리에 접속합니다.</p><div class="route-inline"><span>음악 폴더</span><i>→</i><span>Core</span></div>{link('docs/server.html','서버 운영 방법')}</article><article><span class="option-index">C</span><h3>PC의 음악 폴더</h3><p>Windows 앱의 로컬 모드에서 폴더를 추가합니다. 앱에 포함된 Core가 해당 PC에서 스캔과 라이브러리 처리를 맡습니다.</p><div class="route-inline"><span>로컬 폴더</span><i>→</i><span>Windows 앱</span></div>{link('docs/start.html','로컬 모드 시작')}</article></div></div></section>
<section class="operations container"><div><span class="section-label">운영</span><h2>설정과 데이터의<br>보관 위치까지.</h2><p>서버 데이터와 플레이어 설정의 백업 범위를 구분합니다. 업데이트 시 보존할 데이터, 접속 실패 때 확인할 항목을 문서에 정리했습니다.</p></div><div class="guide-list"><a href="docs/server.html"><div><h3>서버 운영</h3><p>실행 조건 · 환경 변수 · 변환 작업과 캐시</p></div><b>↗</b></a><a href="docs/backup.html"><div><h3>백업과 업데이트</h3><p>설정 파일 · 서버 데이터 · 연결 복구</p></div><b>↗</b></a><a href="docs/support.html"><div><h3>지원 범위</h3><p>플랫폼별 기능과 현재 검증 범위</p></div><b>↗</b></a></div></section>'''
render('server','서버 — Music Core','Music Core 서버의 라이브러리 스캔, 전송과 기록 관리. Navidrome 직접 연결 및 로컬 모드와의 차이.',server)
render('features','전체 기능 — Music Core','탐색, 재생, 스마트 목록, 청취 기록, 전송과 서버 관리 기능을 검색하고 사용 조건을 확인합니다.',feature_directory())
