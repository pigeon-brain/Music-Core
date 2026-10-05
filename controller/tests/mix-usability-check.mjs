// Run from controller with PLAYWRIGHT_MODULE set to an existing runtime.
import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {mkdir} from 'node:fs/promises';
import {createServer} from 'vite';
const require = createRequire(import.meta.url);
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server = await createServer({server: {host: '127.0.0.1', port: 0}, logLevel: 'error'});
const output = '../output/playwright/mix-usability';
const trackIds = ['a3', 'a2', 'a1', 'b2', 'b1'], albumIds = ['a1', 'a2', 'a3', 'b1', 'b2'];
const read = async (page, id) => JSON.parse(await page.getByTestId(id).textContent());
let browser;
try {
  await mkdir(output, {recursive: true});
  await server.listen(); browser = await chromium.launch({headless: true});
  for (const width of [1200, 390]) {
    const page = await browser.newPage({viewport: {width, height: 900}}), errors = [];
    page.on('pageerror', error => errors.push(error.message));
    const capture = async name => {
      const size = await page.evaluate(() => ({client: document.documentElement.clientWidth, scroll: document.documentElement.scrollWidth}));
      await page.screenshot({path: `${output}/${name}-${width}.png`, fullPage: true});
      if (size.scroll > size.client + 1) console.log(await page.evaluate(() => [...document.querySelectorAll('main *')].filter(element => element.getBoundingClientRect().right > document.documentElement.clientWidth + 1).map(element => ({tag: element.tagName, class: element.className, text: element.textContent.slice(0, 60), right: element.getBoundingClientRect().right})).slice(0, 12)));
      assert.ok(size.scroll <= size.client + 1, `${name} horizontal overflow at ${width}px: ${JSON.stringify(size)}`);
    };
    const tags = async () => {
      assert.equal(await page.getByRole('button', {name: 'off vocal 제외 취소', exact: true}).count(), 1);
      assert.equal(await page.getByRole('button', {name: 'instrument 제외 취소', exact: true}).count(), 1);
    };
    const closed = async selector => assert.equal(await page.locator(`${selector}[open]`).count(), 0);
    try {
      await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/mix-preview.html`);
      await page.getByRole('button', {name: '믹스 만들기', exact: true}).waitFor();
      await closed('.mix-advanced');
      await page.getByLabel('제외할 제목 단어', {exact: true}).fill('off vocal, instrument');
      await page.getByRole('button', {name: '추가', exact: true}).click();
      await tags(); await capture('random-input');
      await page.getByRole('button', {name: '믹스 만들기', exact: true}).click();
      await page.locator('.random-mix-results li').first().waitFor();
      assert.equal(await page.locator('.random-mix-results li').count(), 5);
      assert.doesNotMatch(await page.locator('.random-mix-results').textContent(), /off vocal|instrument/i);
      assert.deepEqual(await read(page, 'queue'), ['previous']);
      assert.deepEqual(await read(page, 'playback-calls'), []);
      await capture('random-tracks');
      await page.getByRole('button', {name: '재생', exact: true}).click();
      await page.getByText('선택한 순서로 재생합니다.', {exact: true}).waitFor();
      assert.deepEqual(await read(page, 'queue'), trackIds);
      assert.deepEqual(await read(page, 'playback-calls'), [{action: 'shuffle', values: {shuffled: false}}, {action: 'replace', source: {asset_ids: trackIds}}]);

      await page.getByRole('button', {name: /앨범 단위/}).click();
      await tags();
      assert.equal(await page.locator('.random-mix-results').count(), 0);
      await page.getByRole('button', {name: '믹스 만들기', exact: true}).click();
      await page.locator('.random-mix-results li').first().waitFor();
      assert.deepEqual(await page.locator('.random-mix-results strong').allTextContents(), ['첫 CD 첫 곡', '첫 CD 두 번째 곡', '다음 CD 첫 곡', '두 번째 앨범 첫 곡', '두 번째 앨범 두 번째 곡']);
      assert.deepEqual(await read(page, 'queue'), trackIds);
      assert.equal((await read(page, 'playback-calls')).length, 2);
      assert.doesNotMatch(await page.locator('.random-mix-results').textContent(), /off vocal|instrument/i);
      await capture('random-albums');
      await page.getByRole('button', {name: '재생', exact: true}).click();
      await page.getByText('선택한 순서로 재생합니다.', {exact: true}).waitFor();
      assert.deepEqual(await read(page, 'queue'), albumIds);
      await page.getByRole('button', {name: '큐에 추가', exact: true}).click();
      await page.getByText('큐에 추가했습니다.', {exact: true}).waitFor();
      assert.deepEqual(await read(page, 'queue'), [...albumIds, ...albumIds]);

      await page.getByRole('button', {name: '발견 검사', exact: true}).click();
      await page.getByRole('button', {name: '곡 미리 고르기', exact: true}).waitFor();
      await closed('.mix-advanced'); await closed('.mix-autodj');
      await page.getByLabel('믹스 이름', {exact: true}).fill('복수 제외 검사');
      await page.getByLabel('제외할 제목 단어', {exact: true}).fill('off vocal, instrument');
      await page.getByRole('button', {name: '추가', exact: true}).click();
      await tags(); await capture('discovery-input');
      const before = await read(page, 'queue'), commandCount = (await read(page, 'playback-calls')).length;
      await page.getByRole('button', {name: '곡 미리 고르기', exact: true}).click();
      await page.locator('.mix-results li').first().waitFor();
      assert.equal(await page.locator('.mix-results li').count(), 5);
      assert.doesNotMatch(await page.locator('.mix-results').textContent(), /off vocal|instrument/i);
      assert.deepEqual(await read(page, 'queue'), before);
      assert.equal((await read(page, 'playback-calls')).length, commandCount);
      await closed('.mix-advanced'); await closed('.mix-autodj'); await capture('discovery-preview');
      await page.getByRole('button', {name: '믹스 저장', exact: true}).click();
      await page.getByText('믹스를 저장했습니다.', {exact: true}).waitFor();
      const saved = Object.values(await read(page, 'recipes'))[0];
      assert.equal(saved.name, '복수 제외 검사');
      assert.deepEqual(saved.recipe.rule.children[0].children.map(value => value.value), ['off vocal', 'instrument']);

      await page.getByRole('button', {name: /곡 기반 라디오/}).click();
      await tags();
      assert.equal(await page.getByRole('button', {name: /곡 기반 라디오/}).getAttribute('aria-pressed'), 'true');
      await page.getByRole('button', {name: '곡 미리 고르기', exact: true}).click();
      await page.locator('.mix-results li').first().waitFor();
      assert.equal(await page.locator('.mix-results li').count(), 5);
      assert.doesNotMatch(await page.locator('.mix-results').textContent(), /off vocal|instrument/i);
      assert.deepEqual(await read(page, 'queue'), before);
      await capture('discovery-radio');
      await page.getByRole('button', {name: /조건으로 믹스/}).click();
      await tags();
      await page.getByRole('button', {name: '랜덤 믹스 검사', exact: true}).click();
      await page.getByRole('button', {name: '발견 검사', exact: true}).click();
      await page.getByLabel('저장한 믹스', {exact: true}).selectOption(saved.id);
      await tags();
      assert.equal(await page.getByLabel('믹스 이름', {exact: true}).inputValue(), '복수 제외 검사');
      await page.getByRole('button', {name: '곡 미리 고르기', exact: true}).click();
      await page.locator('.mix-results li').first().waitFor();
      assert.doesNotMatch(await page.locator('.mix-results').textContent(), /off vocal|instrument/i);
      await page.getByRole('button', {name: '이 순서로 재생', exact: true}).click();
      await page.getByText('선곡 결과를 재생합니다.', {exact: true}).waitFor();
      assert.deepEqual(await read(page, 'queue'), trackIds);
      assert.deepEqual((await read(page, 'playback-calls')).at(-1), {action: 'replace', source: {asset_ids: trackIds}});
      await capture('discovery-reopened');

      await page.getByText('다른 공통 조건 추가', {exact: true}).click();
      await page.getByText('저장 필터', {exact: true}).click();
      await page.waitForFunction(() => JSON.parse(document.querySelector('[data-testid="api-calls"]').textContent).some(call => call.path.startsWith('/filter-presets')));
      await page.getByText('0개', {exact: true}).waitFor();
      assert.ok((await read(page, 'api-calls')).some(call => call.path.startsWith('/filter-presets')));
      await page.getByText('소스 비중·중복 방지 설정', {exact: true}).click();
      await page.getByText('자동으로 다음 곡 채우기 · AutoDJ', {exact: true}).click();
      await capture('discovery-expanded');
      assert.deepEqual(errors, []);
      console.log(`Mix DOM exclusion/preview/play/album/save/reopen/mode/default-collapse/overflow passed (${width}px)`);
    } catch (error) {
      await page.screenshot({path: `${output}/failure-${width}.png`, fullPage: true});
      throw error;
    } finally {await page.close();}
  }
} finally {await browser?.close(); await server.close();}
