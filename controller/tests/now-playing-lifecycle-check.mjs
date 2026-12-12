import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';

// Run from controller with PLAYWRIGHT_MODULE pointing to an available runtime.
const require = createRequire(import.meta.url);
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server = await createServer({server: {host: '127.0.0.1', port: 0}, logLevel: 'error'});
let browser;
try {
  await server.listen();
  const port = server.httpServer.address().port;
  browser = await chromium.launch({headless: true});
  const page = await browser.newPage({viewport: {width: 1200, height: 900}, reducedMotion: 'reduce'});
  const failures = [];
  page.on('pageerror', error => failures.push(error.message));
  await page.goto(`http://127.0.0.1:${port}/tests/now-playing-preview.html`);
  await page.getByRole('button', {name: '재생 화면 열기', exact: true}).click();
  await page.locator('.playing-album-list li').first().waitFor();
  await page.evaluate(() => {
    window.lifecycleNodes = ['.player-cover-button', '.playing-album', '.expanded-lyrics', '.now-playing-details'].map(selector => document.querySelector(selector));
    window.lifecycleRequests = [];
    const original = window.fetch;
    window.fetch = (input, options) => {window.lifecycleRequests.push(String(input)); return original(input, options);};
  });
  const initialRequests = await page.evaluate(() => [window.albumRequests, window.lyricsRequests]);
  for (const name of ['커버 집중형', '가사·정보형', '기본형']) {
    await page.getByRole('button', {name: '레이아웃', exact: true}).click();
    await page.getByRole('menuitemradio', {name, exact: true}).click();
    assert.equal(await page.evaluate(() => window.lifecycleNodes.every(node => node.isConnected)), true);
  }
  assert.deepEqual(await page.evaluate(() => [window.albumRequests, window.lyricsRequests]), initialRequests);
  await page.getByRole('button', {name: '미니 재생기로', exact: true}).click();
  await page.locator('.now-playing-workspace').waitFor({state: 'detached'});
  assert.equal(await page.locator('.playing-album-list, .expanded-lyrics, .now-playing-details').count(), 0);
  assert.equal(await page.locator('.track-preferences').count(), 1);
  assert.equal(await page.evaluate(() => window.lifecycleNodes.every(node => !node.isConnected)), true);
  const lyricsBeforeNext = await page.evaluate(() => window.lyricsRequests);
  await page.getByRole('button', {name: '다음 곡', exact: true}).click();
  await page.waitForFunction(() => document.querySelector('.mini-details .player-metadata-link')?.disabled === false);
  assert.equal(await page.evaluate(() => window.lyricsRequests), lyricsBeforeNext);
  assert.equal(await page.evaluate(() => window.lifecycleRequests.filter(url => url.includes('/browse/collections/album/')).every(url => url.endsWith('&limit=1'))), true);
  await page.getByRole('button', {name: '가사 패널', exact: true}).click();
  await page.locator('.lyrics-popover .lyric-lines li').first().waitFor();
  assert.equal(await page.evaluate(() => window.lyricsRequests), lyricsBeforeNext + 1);
  await page.getByRole('button', {name: '가사 패널 닫기', exact: true}).click();
  await page.getByRole('button', {name: '레이아웃', exact: true}).click();
  await page.getByRole('menuitem', {name: '앨범 곡 보기', exact: true}).click();
  await page.locator('.playing-album-list li').first().waitFor();
  assert.equal(await page.locator('.now-playing-workspace').count(), 1);
  assert.equal(await page.evaluate(() => {
    const list = document.querySelector('.album-tracks-card').getBoundingClientRect();
    const scroll = document.querySelector('.now-playing-scroll').getBoundingClientRect();
    return list.top >= scroll.top - 1 && list.top < scroll.bottom;
  }), true, 'mini album shortcut scrolls after the full workspace mounts');
  await page.locator('.now-playing-sheet').getByRole('button', {name: '재생목록', exact: true}).click();
  await page.locator('.queue-panel').waitFor();
  assert.equal(await page.locator('.queue-panel .queue-entries [aria-setsize]').first().getAttribute('aria-setsize'), '32');
  await page.getByRole('button', {name: '재생목록 닫기', exact: true}).click();
  await page.getByRole('button', {name: '미니 재생기로', exact: true}).click();
  await page.locator('.now-playing-header').click({button: 'right'});
  await page.getByRole('menuitemradio', {name: '작은 재생기', exact: true}).click();
  assert.equal(await page.locator('.now-playing-workspace, .mini-cover, .playing-album').count(), 0);
  assert.equal(await page.evaluate(async () => (await import('/src/artworkCache.ts')).artworkCacheStats().activeEntries), 0);
  await page.locator('.now-playing-header').click({button: 'right'});
  await page.getByRole('menuitem', {name: '가사 보기', exact: true}).click();
  await page.locator('.expanded-lyrics .lyric-lines li').first().waitFor();
  assert.equal(await page.evaluate(() => {
    const lyrics = document.querySelector('.expanded-lyrics').getBoundingClientRect();
    const scroll = document.querySelector('.now-playing-scroll').getBoundingClientRect();
    return lyrics.top >= scroll.top - 1 && lyrics.top < scroll.bottom;
  }), true, 'compact lyrics shortcut scrolls after the full workspace mounts');
  await page.getByRole('button', {name: '미니 재생기로', exact: true}).click();
  await page.locator('.mini-details').getByRole('button', {name: 'October Sessions', exact: true}).click();
  await page.locator('.now-playing-sheet').waitFor({state: 'detached'});
  await page.locator('.page-album tbody tr').first().waitFor();

  await page.goto(`http://127.0.0.1:${port}/tests/now-playing-preview.html`);
  await page.evaluate(() => {window.lyricsPayload = {};});
  await page.getByRole('button', {name: '가사 패널', exact: true}).click();
  const popover = page.getByRole('dialog', {name: '현재 곡 가사'});
  await popover.getByRole('alert').filter({hasText: '가사 응답 형식을 읽을 수 없습니다.'}).waitFor();
  await page.evaluate(() => {window.lyricsPayload = {text: '복구된 가사'};});
  await popover.getByRole('button', {name: '가사 다시 불러오기'}).press('Enter');
  await popover.getByText('복구된 가사', {exact: true}).waitFor();
  assert.equal(await popover.locator('summary').evaluate(el => el === document.activeElement), true);
  await popover.getByRole('button', {name: '가사 패널 닫기'}).click();

  await page.evaluate(() => {window.lyricsPayload = {synced:true, lines:[null]};});
  await page.getByRole('button', {name: '재생 화면 열기', exact: true}).click();
  const sheet = page.locator('.now-playing-sheet');
  const lyrics = sheet.locator('.expanded-lyrics');
  await lyrics.getByRole('alert').filter({hasText: '가사 응답 형식을 읽을 수 없습니다.'}).waitFor();
  await sheet.getByRole('button', {name: '재생목록', exact: true}).click();
  await page.locator('.queue-panel').waitFor();
  assert.equal(await page.locator('.queue-panel .queue-entries [aria-setsize]').first().getAttribute('aria-setsize'), '32');
  await page.getByRole('button', {name: '재생목록 닫기', exact: true}).click();
  await page.evaluate(() => {window.lyricsError = true;});
  await sheet.getByRole('button', {name: '다음 곡', exact: true}).click();
  await lyrics.getByRole('alert').filter({hasText: '가사를 읽을 수 없습니다.'}).waitFor();
  assert.equal(await page.evaluate(() => window.lastCommand.action), 'next');
  await page.evaluate(() => {
    window.lyricsError = false;
    window.lyricsPayload = {source:null, synced:false, text:'', lines:[]};
  });
  await lyrics.getByRole('button', {name: '가사 다시 불러오기'}).click();
  await lyrics.getByText('등록된 가사 없음', {exact: true}).waitFor();

  await page.goto(`http://127.0.0.1:${port}/tests/offline-preview.html?malformed-lyrics`);
  const saved = page.locator('.offline-player');
  await saved.getByRole('alert').filter({hasText: '저장된 가사 형식을 읽을 수 없습니다.'}).waitFor();
  await saved.getByRole('button', {name: '저장곡 계속 재생'}).click();
  await saved.getByRole('button', {name: '저장곡 일시정지'}).waitFor();
  await page.goto(`http://127.0.0.1:${port}/tests/offline-preview.html`);
  await saved.getByText('저장된 가사', {exact: true}).waitFor();

  await page.setViewportSize({width:390,height:844});
  await page.goto(`http://127.0.0.1:${port}/tests/now-playing-preview.html?credit-identities`);
  await page.getByRole('button', {name: '재생 화면 열기', exact: true}).click();
  const first = '같은 이름 · MusicBrainz · 11111111-1111-4111-8111-111111111111';
  const second = '같은 이름 · MusicBrainz · 22222222-2222-4222-8222-222222222222';
  await sheet.locator('.expanded-artist').getByRole('button',{name:first,exact:true}).waitFor();
  await sheet.locator('.expanded-artist').getByRole('button',{name:second,exact:true}).waitFor();
  const creditList = sheet.locator('.now-playing-credits');
  assert.equal(await creditList.locator('li').count(),4);
  for (const [label,id,role] of [
    [`${first} · 작사`,'00000000-0000-4000-8000-000000000800','lyricist'],
    [`${second} · 피처링`,'00000000-0000-4000-8000-000000000801','featured'],
    ['합성 지휘자 · 지휘','00000000-0000-4000-8000-000000000803','conductor'],
  ]) {
    await creditList.getByRole('button',{name:label,exact:true}).click();
    await page.waitForFunction(({id,role}) => window.artistTrackRequests?.some(request=>request.id===id&&request.role===role),{id,role});
    await page.getByRole('button',{name:'곡 정보와 태그',exact:true}).waitFor();
    assert.equal(await page.getByRole('button',{name:'곡 정보와 태그',exact:true}).count(),1);
    assert.equal(await page.getByText('Night Train 4',{exact:true}).count(),0);
    await page.goBack();
    await creditList.getByRole('button',{name:label,exact:true}).waitFor();
  }
  await creditList.getByRole('button',{name:`${second} · 피처링`,exact:true}).click();
  await page.getByRole('button',{name:'곡 정보와 태그',exact:true}).click();
  const trackInfo = page.getByRole('dialog',{name:'곡 정보'});
  for (const label of ['태그 이름 자동 분리','이름으로 자동 연결','수동 지정','MusicBrainz']) {
    await trackInfo.locator('.credit-source').getByText(label,{exact:true}).waitFor();
  }
  await trackInfo.getByText('원본 태그와 연결 근거',{exact:true}).click();
  await trackInfo.getByText('원본 파일에 기록한 참여자 표기',{exact:true}).waitFor();
  await trackInfo.getByText('원본 파일에 기록한 앨범 아티스트',{exact:true}).waitFor();
  const evidence = trackInfo.locator('.credit-evidence').getByRole('link');
  assert.equal(await evidence.count(),1);
  assert.equal(await evidence.getAttribute('href'),'https://musicbrainz.org/recording/11111111-1111-4111-8111-111111111111');
  await trackInfo.getByRole('button',{name:`${first} · 작사가`,exact:true}).click();
  await page.waitForFunction(() => window.artistTrackRequests?.at(-1)?.role==='lyricist'
    &&window.artistTrackRequests.at(-1).id==='00000000-0000-4000-8000-000000000800');
  await page.goBack();
  await trackInfo.getByRole('button',{name:`${first} · 작사가`,exact:true}).waitFor();

  await page.goto(`http://127.0.0.1:${port}/tests/now-playing-preview.html?credit-identities&legacy-core`);
  await page.getByRole('button', {name:'재생 화면 열기',exact:true}).click();
  await creditList.getByText('피처링 · 리믹스',{exact:true}).waitFor();
  assert.equal(await creditList.getByRole('button',{name:`${second} · 피처링`,exact:true}).count(),0);
  await creditList.getByRole('button',{name:second,exact:true}).click();
  await page.waitForFunction(() => window.artistDetailRequests?.includes('00000000-0000-4000-8000-000000000801'));

  await page.goto(`http://127.0.0.1:${port}/tests/now-playing-preview.html?direct-credits`);
  await page.getByRole('button',{name:second,exact:true}).click();
  assert.equal(await page.evaluate(() => window.selectedCredit),'00000000-0000-4000-8000-000000000801');
  await page.getByText('지휘자',{exact:true}).waitFor();
  assert.equal(await page.getByRole('button',{name:'참여자 수정',exact:true}).count(),0);
  assert.deepEqual(failures, []);
  console.log('PASS: player layouts, lyrics recovery, and role links with distinct homonym identities in Core playback and direct credits');
} finally {
  await browser?.close();
  await server.close();
}
