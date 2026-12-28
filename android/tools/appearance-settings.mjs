import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const target = 'android/app/src/main/java/com/cloudgeek/spool/android/NativeAppearanceSettings.java';

// 只生成设置的展示模型；持久化校验与默认值继续由既有偏好入口负责。
export function readAppearanceSettings({ root = repository } = {}) {
  const schema = JSON.parse(fs.readFileSync(path.join(root, 'ui/appearance-settings.json'), 'utf8'));
  if (schema.version !== 1 || !Array.isArray(schema.groups) || !schema.groups.length)
    throw new Error('Invalid appearance settings schema');
  const text = value => typeof value === 'string' && value.length > 0;
  const fields = new Set(), groups = new Set();
  function validateField(field, id) {
    if (!field || !text(field.label) || !Array.isArray(field.options) || !field.options.length
        || (field.enabled !== undefined && typeof field.enabled !== 'boolean'))
      throw new Error(`Invalid appearance settings field: ${id}`);
    const values = new Set();
    for (const option of field.options) {
      if (!text(option.value) || !text(option.label) || values.has(option.value))
        throw new Error(`Invalid appearance settings option: ${id}`);
      values.add(option.value);
    }
  }
  validateField(schema.textSize, 'text_size');
  for (const group of schema.groups) {
    if (!text(group.id) || groups.has(group.id) || !text(group.label) || !text(group.icon)
        || !text(group.resetLabel) || !text(group.help) || !Array.isArray(group.fields) || !group.fields.length)
      throw new Error('Invalid appearance settings group');
    groups.add(group.id);
    for (const field of group.fields) {
      if (!text(field.id) || fields.has(field.id)) throw new Error('Invalid appearance settings field ID');
      fields.add(field.id); validateField(field, field.id);
    }
  }
  return schema;
}

export function appearanceSettingsJava(schema) {
  const quote = JSON.stringify;
  const field = (value, id = value.id) => `new Field(${quote(id)}, ${quote(value.label)}, List.of(${value.options
    .map(option => `new Option(${quote(option.value)}, ${quote(option.label)})`).join(', ')}), ${value.enabled !== false})`;
  return `package com.cloudgeek.spool.android;

import java.util.List;

/** 由 ui/appearance-settings.json 生成；选项、文案键和图标不在 Android 手工复制。 */
final class NativeAppearanceSettings {
    static final class Option {
        final String value, label;
        Option(String value, String label) { this.value = value; this.label = label; }
    }
    static final class Field {
        final String id, label;
        final List<Option> options;
        final boolean enabled;
        Field(String id, String label, List<Option> options, boolean enabled) {
            this.id = id; this.label = label; this.options = options; this.enabled = enabled;
        }
    }
    static final class Group {
        final String id, label, icon, resetLabel, help;
        final List<Field> fields;
        Group(String id, String label, String icon, String resetLabel, String help, List<Field> fields) {
            this.id = id; this.label = label; this.icon = icon;
            this.resetLabel = resetLabel; this.help = help; this.fields = fields;
        }
    }
    static final Field TEXT_SIZE = ${field(schema.textSize, 'text_size')};
    static final List<Group> GROUPS = List.of(
${schema.groups.map(group => `        new Group(${[group.id, group.label, group.icon, group.resetLabel, group.help].map(quote).join(', ')}, List.of(
${group.fields.map(value => `            ${field(value)}`).join(',\n')}))`).join(',\n')}
    );
    static boolean fieldEnabled(String groupId, String fieldId) {
        for (Group group : GROUPS) if (group.id.equals(groupId))
            for (Field field : group.fields) if (field.id.equals(fieldId)) return field.enabled;
        return false;
    }
}
`;
}

export function generateAppearanceSettings({ root = repository, check = false } = {}) {
  const contents = appearanceSettingsJava(readAppearanceSettings({ root }));
  const file = path.join(root, target);
  if (check) {
    if (!fs.existsSync(file) || fs.readFileSync(file, 'utf8') !== contents)
      throw new Error(`Web/native appearance settings drift: ${target}`);
  } else if (!fs.existsSync(file) || fs.readFileSync(file, 'utf8') !== contents) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, contents);
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  generateAppearanceSettings({ check: process.argv.includes('--check') });
}
