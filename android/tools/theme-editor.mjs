import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const target = 'android/app/src/main/java/com/cloudgeek/spool/android/NativeThemeEditorSettings.java';

// 编辑器与 Web 读取同一角色展示契约；严格文件解析器继续负责允许字段边界。
export function readThemeEditor({ root = repository } = {}) {
  const schema = JSON.parse(fs.readFileSync(path.join(root, 'ui/theme-editor.json'), 'utf8'));
  if (schema.version !== 1 || !Array.isArray(schema.roles) || schema.roles.length !== 8)
    throw new Error('Invalid theme editor schema');
  const ids = new Set(), variables = new Set();
  for (const role of schema.roles) {
    if (!/^[a-z]+$/.test(role.id) || ids.has(role.id) || typeof role.label !== 'string' || !role.label
        || !/^--[a-z-]+$/.test(role.variable) || variables.has(role.variable) || typeof role.advanced !== 'boolean')
      throw new Error('Invalid theme editor role');
    ids.add(role.id); variables.add(role.variable);
  }
  return schema;
}

export function themeEditorJava(schema) {
  return `package com.cloudgeek.spool.android;

import java.util.List;

/** 由 ui/theme-editor.json 生成；角色、文案键和预览变量不在 Android 手工复制。 */
final class NativeThemeEditorSettings {
    static final class Role {
        final String id, label, variable;
        final boolean advanced;
        Role(String id, String label, String variable, boolean advanced) {
            this.id = id; this.label = label; this.variable = variable; this.advanced = advanced;
        }
    }
    static final List<Role> ROLES = List.of(
${schema.roles.map(role => `        new Role(${[role.id, role.label, role.variable].map(JSON.stringify).join(', ')}, ${role.advanced})`).join(',\n')}
    );
}
`;
}

export function generateThemeEditor({ root = repository, check = false } = {}) {
  const source = themeEditorJava(readThemeEditor({ root }));
  const file = path.join(root, target);
  if (check) {
    if (!fs.existsSync(file) || fs.readFileSync(file, 'utf8') !== source)
      throw new Error(`Web/native theme editor drift: ${target}`);
  } else if (!fs.existsSync(file) || fs.readFileSync(file, 'utf8') !== source) {
    fs.mkdirSync(path.dirname(file), { recursive: true }); fs.writeFileSync(file, source);
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url))
  generateThemeEditor({ check: process.argv.includes('--check') });
