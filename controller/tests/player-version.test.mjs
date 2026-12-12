import test from 'node:test';
import assert from 'node:assert/strict';
import {isPlayerVersion, newerVersion, releaseUrl} from '../src/playerVersion.ts';

test('desktop and Android open the same public release', () => {
  const expected = 'https://github.com/pigeon-brain/Music-Core/releases/tag/v0.7.8';
  assert.equal(releaseUrl('0.7.8'), expected);
  assert.equal(releaseUrl('0.7.8-dev'), expected);
  assert.equal(newerVersion('0.7.8-dev', '0.7.8'), false);
  assert.equal(newerVersion('0.7.8', '0.7.8-dev'), false);
  assert.equal(newerVersion('0.7.10', '0.7.9-dev'), true);
  assert.equal(newerVersion('0.7.11', '0.8.0'), false);
});

test('invalid versions cannot supply a download destination', () => {
  for (const version of [null, 7, '../latest', '0.7.8?redirect=1', '0.7.8-dev/other', '0.7.8-beta']) {
    assert.equal(isPlayerVersion(version), false);
    assert.throws(() => releaseUrl(version));
  }
});
