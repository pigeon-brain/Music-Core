// Run from controller; PLAYWRIGHT_MODULE may point to an existing runtime.
import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';
const require = createRequire(import.meta.url);
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server = await createServer({server: {host: '127.0.0.1', port: 0}, logLevel: 'error'});
let browser;
const title = value => ({kind: 'condition', field: 'title', op: 'contains', value});
const read = async (page, id) => JSON.parse(await page.getByTestId(id).textContent());
try {
  await server.listen();
  browser = await chromium.launch({headless: true});
  for (const width of [1200, 390]) {
    const page = await browser.newPage({viewport: {width, height: 900}}), errors = [];
    page.on('pageerror', error => errors.push(error.message));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/rule-editor-preview.html`);
    const root = page.locator('fieldset').first();
    const mode = root.locator(':scope > legend select');
    const add = root.locator(':scope > .rule-actions').getByRole('button', {name: '조건', exact: true});
    await add.waitFor();
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [title('off vocal')]});
    assert.equal(await page.getByRole('button', {name: '조건 삭제', exact: true}).count(), 0);
    assert.deepEqual(await read(page, 'matches'), ['Song', 'Song (instrumental)', 'Song (karaoke)', 'Song (acoustic)']);

    // The second exclusion inherits its field/operator and saves one NOT child.
    await add.click();
    assert.equal(await page.getByLabel('조건 필드', {exact: true}).nth(1).inputValue(), 'title');
    assert.equal(await page.getByLabel('조건 연산자', {exact: true}).nth(1).inputValue(), 'contains');
    await page.getByLabel('조건 값', {exact: true}).nth(1).fill('instrumental');
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: [title('off vocal'), title('instrumental')]}]});
    assert.equal(await page.getByLabel('조건 결합', {exact: true}).count(), 1);
    assert.deepEqual(await read(page, 'matches'), ['Song', 'Song (karaoke)', 'Song (acoustic)']);
    await add.click();
    await page.getByLabel('조건 값', {exact: true}).nth(2).fill('karaoke');
    assert.deepEqual(await read(page, 'matches'), ['Song', 'Song (acoustic)']);
    await root.locator(':scope > .rule-child > button[aria-label="조건 삭제"]').nth(1).click();
    const remaining = [title('off vocal'), title('karaoke')];
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: remaining}]});
    assert.equal(await page.getByLabel('조건 값', {exact: true}).nth(1).inputValue(), 'karaoke');

    // Switching a multi-condition group must retain all branches.
    await mode.selectOption('all');
    assert.deepEqual(await read(page, 'rule'), {kind: 'all', children: remaining});
    assert.deepEqual(await read(page, 'matches'), []);
    await mode.selectOption('any');
    assert.deepEqual(await read(page, 'rule'), {kind: 'any', children: remaining});
    assert.deepEqual(await read(page, 'matches'), ['Song (off vocal)', 'Song (off vocal instrumental)', 'Song (karaoke)']);
    await mode.selectOption('not');
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: remaining}]});
    await page.getByRole('button', {name: '저장 후 다시 열기', exact: true}).click();
    assert.equal(await page.getByLabel('조건 값', {exact: true}).count(), 2);
    await root.locator(':scope > .rule-child > button[aria-label="조건 삭제"]').first().click();
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: [title('karaoke')]}]});
    assert.equal(await page.getByRole('button', {name: '조건 삭제', exact: true}).count(), 0);

    // Existing NOT(ANY(...)) reopens as exclusions; editing retains its wrapper.
    await page.getByRole('button', {name: '복수 제외 불러오기', exact: true}).click();
    await page.getByLabel('조건 값', {exact: true}).nth(1).fill('acoustic');
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: [title('off vocal'), title('acoustic')]}]});

    // Existing NOT(ALL(...)) excludes only matches of the entire saved group.
    await page.getByRole('button', {name: '중첩 제외 불러오기', exact: true}).click();
    assert.equal(await page.getByLabel('조건 결합', {exact: true}).count(), 2);
    assert.deepEqual(await read(page, 'matches'), ['Song', 'Song (off vocal)', 'Song (instrumental)', 'Song (karaoke)', 'Song (acoustic)']);
    await page.getByLabel('조건 값', {exact: true}).nth(1).fill('karaoke');
    const savedGroup = {kind: 'all', children: [title('off vocal'), title('karaoke')]};
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [savedGroup]});
    await add.click();
    await page.getByLabel('조건 필드', {exact: true}).last().selectOption('title');
    await page.getByLabel('조건 값', {exact: true}).last().fill('instrumental');
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: [savedGroup, title('instrumental')]}]});
    assert.deepEqual(await read(page, 'matches'), ['Song', 'Song (off vocal)', 'Song (karaoke)', 'Song (acoustic)']);
    await page.getByRole('button', {name: '저장 후 다시 열기', exact: true}).click();
    assert.equal(await page.getByTestId('validation').textContent(), '유효');
    assert.equal(await page.getByLabel('조건 결합', {exact: true}).count(), 2);
    await mode.selectOption('all');
    assert.deepEqual(await read(page, 'rule'), {kind: 'all', children: [savedGroup, title('instrumental')]});
    await mode.selectOption('not');
    await root.locator(':scope > .rule-child > button[aria-label="조건 삭제"]').last().click();
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: [savedGroup]}]});
    // Group addition is also available inside an exclusion group.
    await root.locator(':scope > .rule-actions').getByRole('button', {name: '그룹', exact: true}).click();
    const withGroup = await read(page, 'rule');
    assert.equal(withGroup.children.length, 1);
    assert.equal(withGroup.children[0].children[1].kind, 'any');
    assert.equal(await page.getByTestId('validation').textContent(), '유효');

    // A saved NOT(NOT(...)) keeps both negations when edited or expanded.
    await page.getByRole('button', {name: '이중 제외 불러오기', exact: true}).click();
    assert.deepEqual(await read(page, 'matches'), ['Song (off vocal)', 'Song (off vocal instrumental)']);
    await page.getByLabel('조건 값', {exact: true}).fill('karaoke');
    const innerNot = {kind: 'not', children: [title('karaoke')]};
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [innerNot]});
    await add.click();
    await page.getByLabel('조건 필드', {exact: true}).last().selectOption('title');
    await page.getByLabel('조건 값', {exact: true}).last().fill('instrumental');
    assert.deepEqual(await read(page, 'rule'), {kind: 'not', children: [{kind: 'any', children: [innerNot, title('instrumental')]}]});
    assert.deepEqual(await read(page, 'matches'), ['Song (karaoke)']);
    assert.equal(await page.getByTestId('validation').textContent(), '유효');
    assert.deepEqual(errors, []);
    await page.close();
    console.log(`RuleEditor DOM add/remove/switch/reopen/nested validation passed (${width}px)`);
  }
} finally {
  await browser?.close();
  await server.close();
}
