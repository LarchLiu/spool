import assert from 'node:assert/strict';
import test from 'node:test';
import { mkdir, readFile, rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { createScratch } from '../../tools/test-scratch.mjs';
import { generateThemeEditor, readThemeEditor, themeEditorJava } from './theme-editor.mjs';

async function fixture(t, change = () => {}) {
  const root = await createScratch('theme-editor-generator');
  t.after(() => rm(root, { recursive: true, force: true }));
  const schema = structuredClone(readThemeEditor()); change(schema);
  await mkdir(join(root, 'ui'));
  await writeFile(join(root, 'ui/theme-editor.json'), JSON.stringify(schema));
  return root;
}

test('主题角色、标签与变量由共享模型生成且可检测漂移', async t => {
  const root = await fixture(t); const schema = readThemeEditor({ root });
  generateThemeEditor({ root }); generateThemeEditor({ root, check: true });
  const target = join(root, 'android/app/src/main/java/com/cloudgeek/spool/android/NativeThemeEditorSettings.java');
  assert.equal(await readFile(target, 'utf8'), themeEditorJava(schema));
  await writeFile(target, 'synthetic drift');
  assert.throws(() => generateThemeEditor({ root, check: true }), /drift/);
});

test('模型拒绝未知版本、重复角色与变量和不完整展示契约', async t => {
  for (const change of [
    schema => { schema.version = 2; },
    schema => { schema.roles[1].id = schema.roles[0].id; },
    schema => { schema.roles[1].variable = schema.roles[0].variable; },
    schema => { schema.roles[0].label = ''; },
    schema => { delete schema.roles[0].advanced; },
  ]) {
    const root = await fixture(t, change);
    assert.throws(() => readThemeEditor({ root }), /Invalid theme editor/);
  }
});
