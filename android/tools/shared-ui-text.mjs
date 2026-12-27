// 只接受目录自有的字符串翻译，源码中的原型属性名不是翻译条目。
export function hasSharedTranslation(catalogs, key) {
  return catalogs.every(catalog => Object.hasOwn(catalog, key) && typeof catalog[key] === 'string');
}

// 设置文案来自共享模型，不依赖 Web 或原生界面是否出现对应字面量。
export function appearanceSettingsTextKeys(schema) {
  const keys = new Set();
  const add = value => {
    if (typeof value === 'string') keys.add(value);
  };
  const addField = field => {
    add(field?.label);
    for (const option of field?.options ?? []) add(option.label);
  };
  addField(schema.textSize);
  for (const group of schema.groups ?? []) {
    add(group.label);
    add(group.resetLabel);
    add(group.help);
    for (const field of group.fields ?? []) addField(field);
  }
  for (const message of schema.messages ?? []) add(message);
  return keys;
}

// 编辑器的颜色角色和提示也由共享模型提供，不扫描技术字段或颜色变量。
export function themeEditorTextKeys(schema) {
  return new Set([
    ...(schema.roles ?? []).map(role => role.label),
    ...(schema.messages ?? []),
  ].filter(value => typeof value === 'string'));
}
