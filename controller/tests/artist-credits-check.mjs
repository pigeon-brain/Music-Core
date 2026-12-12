import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';

const require = createRequire(import.meta.url);
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server = await createServer({server: {host: '127.0.0.1', port: 0}, logLevel: 'error'});
let browser;
try {
  await server.listen();
  browser = await chromium.launch({headless: true});
  const page = await browser.newPage();
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  page.on('dialog', dialog => dialog.accept());
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/artist-credits-preview.html`);
  const button = name => page.getByRole('button', {name, exact: true});
  const edit = button('참여자 수정');
  const save = button('참여자 저장');
  const name = page.getByRole('textbox', {name: '참여자 1 이름', exact: true});
  await edit.click();
  await name.fill('Draft for first asset');
  await page.evaluate(() => {window.artistCreditsFixture.deferRead = true;});
  await button('다른 곡').click();
  await page.waitForFunction(() => !!window.artistCreditsFixture.pendingRead);
  assert.equal(await save.count(), 0);
  assert.equal(await name.count(), 0);
  assert.equal(await page.getByText('Same asset original', {exact: true}).count(), 0);
  await page.evaluate(() => window.artistCreditsFixture.pendingRead.resolve('Second asset artist', 7));
  await edit.click();
  assert.equal(await name.inputValue(), 'Second asset artist');

  await page.evaluate(() => {window.artistCreditsFixture.deferWrite = true;});
  await name.fill('Draft for second asset');
  await save.click();
  await page.waitForFunction(() => !!window.artistCreditsFixture.pendingWrite);
  await button('다른 연결').click();
  await page.waitForFunction(() => window.artistCreditsFixture.calls.some(call => call.source === 1 && call.method === 'GET'));
  assert.equal(await save.count(), 0);
  await page.evaluate(() => window.artistCreditsFixture.pendingWrite.resolve('Stale write result', 8));
  await page.evaluate(() => window.artistCreditsFixture.pendingRead.resolve('Other connection artist', 7));
  await edit.waitFor();
  assert.equal(await button('Other connection artist').count(), 1);
  assert.equal(await button('Stale write result').count(), 0);
  assert.equal(await page.evaluate(() => window.artistCreditsFixture.changes), 0);

  // Evidence deletion also belongs to the original track, even if the mock
  // deliberately returns after the editor has switched.
  await button('온라인 정보 적용 취소').click();
  await page.waitForFunction(() => !!window.artistCreditsFixture.pendingWrite);
  await button('다른 곡').click();
  await page.waitForFunction(() => !!window.artistCreditsFixture.pendingRead);
  await page.evaluate(() => window.artistCreditsFixture.pendingWrite.resolve('Stale evidence result', 8));
  await page.evaluate(() => window.artistCreditsFixture.pendingRead.resolve('First asset on new connection', 7));
  await edit.click();
  assert.equal(await name.inputValue(), 'First asset on new connection');
  assert.equal(await page.evaluate(() => window.artistCreditsFixture.changes), 0);

  await name.fill('Draft on conflict');
  await page.evaluate(() => {window.artistCreditsFixture.conflict = true;});
  await save.click();
  await page.waitForFunction(() => !!window.artistCreditsFixture.pendingRead);
  assert.equal(await save.isDisabled(), true);
  await page.evaluate(() => window.artistCreditsFixture.pendingRead.fail());
  await button('최신 참여자 다시 불러오기').click();
  await page.waitForFunction(() => !!window.artistCreditsFixture.pendingRead);
  await page.evaluate(() => window.artistCreditsFixture.pendingRead.resolve('Latest credits', 9));
  await button('Latest credits').waitFor();
  assert.equal(await name.inputValue(), 'Draft on conflict');
  assert.equal(await save.isDisabled(), true);
  await button('최신 참여자 확인 완료').click();
  await page.evaluate(() => {window.artistCreditsFixture.deferWrite = false;});
  await save.click();
  await edit.waitFor();
  assert.deepEqual(await page.evaluate(() => window.artistCreditsFixture.calls.filter(c => c.method === 'PUT').at(-1).body), {
    expected_version: 9, credits: [{name: 'Draft on conflict', role: 'primary', musicbrainz_id: null}],
  });
  assert.equal(await page.evaluate(() => window.artistCreditsFixture.changes), 1);
  assert.deepEqual(errors, []);
  console.log('PASS artist credits isolate switched asset and connection; stale writes and evidence deletes cannot update that editor; conflicts keep draft and require review of latest version');
} finally {
  await browser?.close();
  await server.close();
}
