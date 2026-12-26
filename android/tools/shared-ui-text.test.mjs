import assert from 'node:assert/strict';
import {test} from 'node:test';
import {hasSharedTranslation} from './shared-ui-text.mjs';

test('源码中的继承属性名不成为翻译', () => {
  const catalogs = [{Ready: 'Ready'}, {Ready: '就绪'}, {Ready: '準備完了'}];
  assert.equal(hasSharedTranslation(catalogs, 'Ready'), true);
  for (const key of ['__proto__', 'constructor', 'toString', 'valueOf', 'hasOwnProperty']) {
    assert.equal(hasSharedTranslation(catalogs, key), false, key);
  }
});

test('每个语言目录必须有自有的字符串翻译', () => {
  for (const value of [undefined, null, {}, [], 1, true]) {
    assert.equal(hasSharedTranslation([{Ready: 'Ready'}, {Ready: value}], 'Ready'), false);
  }
  assert.equal(hasSharedTranslation([{Ready: 'Ready'}, {}], 'Ready'), false);
  assert.equal(hasSharedTranslation([{Ready: 'Ready'}, Object.create({Ready: '就绪'})], 'Ready'), false);
  assert.equal(hasSharedTranslation([{Ready: ''}, {Ready: ''}], 'Ready'), true);
});

test('显式声明的原型同名翻译仍按普通字符串处理', () => {
  const catalog = JSON.parse('{"__proto__":"原型","constructor":"构造器"}');
  assert.equal(hasSharedTranslation([catalog], '__proto__'), true);
  assert.equal(hasSharedTranslation([catalog], 'constructor'), true);
});
