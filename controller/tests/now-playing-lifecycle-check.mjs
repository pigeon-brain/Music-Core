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
  for (const name of ['커버 집중형', '스크롤 정보형', '기본형']) {
    await page.getByRole('button', {name, exact: true}).click();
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
  await page.getByRole('button', {name: '앨범 곡 보기', exact: true}).click();
  await page.locator('.playing-album-list li').first().waitFor();
  assert.equal(await page.locator('.now-playing-workspace').count(), 1);
  assert.equal(await page.evaluate(() => {
    const list = document.querySelector('.album-tracks-card').getBoundingClientRect();
    const scroll = document.querySelector('.now-playing-scroll').getBoundingClientRect();
    return list.top >= scroll.top - 1 && list.top < scroll.bottom;
  }), true, 'mini album shortcut scrolls after the full workspace mounts');
  await page.locator('.now-playing-sheet').getByRole('button', {name: '재생목록', exact: true}).click();
  await page.locator('.queue-panel').waitFor();
  assert.equal(await page.locator('.queue-panel .queue-entries li').count(), 32);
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
  assert.deepEqual(failures, []);
  console.log('PASS: scenes retain DOM and requests; mini releases full cards, loads lyrics on demand, preserves album links/jump and queue');
} finally {
  await browser?.close();
  await server.close();
}
