// 只接受目录自有的字符串翻译，源码中的原型属性名不是翻译条目。
export function hasSharedTranslation(catalogs, key) {
  return catalogs.every(catalog => Object.hasOwn(catalog, key) && typeof catalog[key] === 'string');
}
