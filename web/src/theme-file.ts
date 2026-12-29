import type { ColorOverrides } from "./appearance-preferences";

export type ThemeBase = "spool" | "paper" | "mist" | "forest" | "graphite";
export type ThemeFile = Readonly<{
  version: 1;
  name: string;
  base: ThemeBase;
  light?: Readonly<ColorOverrides>;
  dark?: Readonly<ColorOverrides>;
}>;

const maximumBytes = 65_536;
const bases: readonly string[] = [
  "spool",
  "paper",
  "mist",
  "forest",
  "graphite",
];
const roles: readonly string[] = [
  "accent",
  "background",
  "sidebar",
  "elevated",
  "input",
  "text",
  "muted",
  "border",
];

// 不让编码器把未配对代理项悄悄替换为 U+FFFD；同时限制原始 UTF-8 字节数。
function checkUnicode(text: string): void {
  let bytes = 0;
  for (let index = 0; index < text.length; index++) {
    const unit = text.charCodeAt(index);
    if (unit <= 0x7f) bytes++;
    else if (unit <= 0x7ff) bytes += 2;
    else if (unit >= 0xd800 && unit <= 0xdbff) {
      const next = text.charCodeAt(++index);
      if (!(next >= 0xdc00 && next <= 0xdfff))
        throw new Error("主题文件包含未配对的 Unicode 代理项。");
      bytes += 4;
    } else if (unit >= 0xdc00 && unit <= 0xdfff)
      throw new Error("主题文件包含未配对的 Unicode 代理项。");
    else bytes += 3;
    if (bytes > maximumBytes) throw new Error("主题文件不能超过 65536 字节。");
  }
}

// 只读取契约允许的两层对象；不递归遍历未知数据，也不采用会丢失重复键的 JSON.parse。
class ThemeFileParser {
  private position = 0;

  constructor(private readonly text: string) {}

  parse(): ThemeFile {
    let version: 1 | undefined;
    let name: string | undefined;
    let base: ThemeBase | undefined;
    let light: Readonly<ColorOverrides> | undefined;
    let dark: Readonly<ColorOverrides> | undefined;
    this.object((key) => {
      switch (key) {
        case "version":
          this.version();
          version = 1;
          break;
        case "name": {
          const raw = this.string();
          // 必须在 trim 之前检查，避免首尾控制字符被静默删除。
          if (/[\u0000-\u001f\u007f-\u009f]/u.test(raw))
            throw new Error("主题名称不能包含控制字符。");
          name = raw.trim();
          const length = [...name].length;
          if (length < 1 || length > 64)
            throw new Error("主题名称必须为 1 至 64 个 Unicode 码点。");
          break;
        }
        case "base": {
          const value = this.string();
          if (!bases.includes(value)) throw new Error("未知的主题基础配色。");
          base = value as ThemeBase;
          break;
        }
        case "light":
          light = this.colors();
          break;
        case "dark":
          dark = this.colors();
          break;
        default:
          throw new Error("主题文件包含未知字段。");
      }
    });
    this.space();
    if (this.position !== this.text.length) this.invalidJSON();
    if (version === undefined || name === undefined || base === undefined)
      throw new Error("主题文件缺少 version、name 或 base。");
    return Object.freeze({
      version,
      name,
      base,
      ...(light === undefined ? {} : { light }),
      ...(dark === undefined ? {} : { dark }),
    });
  }

  private colors(): Readonly<ColorOverrides> {
    const colors: ColorOverrides = {};
    this.object((key) => {
      if (!roles.includes(key)) throw new Error("主题配色包含未知角色。");
      const color = this.string();
      if (color.length !== 7 || !/^#[0-9a-fA-F]{6}$/.test(color))
        throw new Error("主题颜色只接受不透明的 #RRGGBB。");
      colors[key as keyof ColorOverrides] = color.toUpperCase();
    });
    return Object.freeze(colors);
  }

  private object(member: (key: string) => void): void {
    this.symbol("{");
    const keys = new Set<string>();
    this.space();
    if (this.take("}")) return;
    while (true) {
      const key = this.string();
      if (keys.has(key)) throw new Error("主题文件包含重复的 JSON 键。");
      keys.add(key);
      this.symbol(":");
      member(key);
      this.space();
      if (this.take("}")) return;
      this.symbol(",");
    }
  }

  private string(): string {
    this.symbol('"');
    let result = "";
    while (this.position < this.text.length) {
      const character = this.text[this.position++];
      if (character === '"') {
        // 再检查转义解码后的字符串，包括任意层级的键名。
        checkUnicode(result);
        return result;
      }
      if (character.charCodeAt(0) < 0x20) this.invalidJSON();
      if (character !== "\\") {
        result += character;
        continue;
      }
      const escape = this.text[this.position++];
      switch (escape) {
        case '"':
        case "\\":
        case "/":
          result += escape;
          break;
        case "b":
          result += "\b";
          break;
        case "f":
          result += "\f";
          break;
        case "n":
          result += "\n";
          break;
        case "r":
          result += "\r";
          break;
        case "t":
          result += "\t";
          break;
        case "u": {
          const hex = this.text.slice(this.position, this.position + 4);
          if (!/^[0-9a-fA-F]{4}$/.test(hex)) this.invalidJSON();
          result += String.fromCharCode(Number.parseInt(hex, 16));
          this.position += 4;
          break;
        }
        default:
          this.invalidJSON();
      }
    }
    return this.invalidJSON();
  }

  private version(): void {
    this.space();
    const token = /^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/.exec(
      this.text.slice(this.position),
    )?.[0];
    if (!token) this.invalidJSON();
    this.position += token.length;
    // 数学上等于 1 的合法 JSON 数字均可用；不让浮点舍入把较新版本误认成 1。
    const [mantissa, exponent = "0"] = token.split(/[eE]/);
    const fraction = mantissa.includes(".")
      ? mantissa.length - mantissa.indexOf(".") - 1
      : 0;
    const digits = mantissa.replace(".", "");
    // 从两端线性扫描；尾锚正则会在长零串后有非零数字时反复回溯。
    let start = 0,
      end = digits.length;
    while (end > 0 && digits[end - 1] === "0") end--;
    while (start < end && digits[start] === "0") start++;
    if (
      digits.slice(start, end) !== "1" ||
      Number(exponent) !== fraction - (digits.length - end)
    )
      throw new Error("不支持此主题文件版本。");
  }

  private space(): void {
    while (/^[\x20\t\n\r]$/.test(this.text[this.position] ?? ""))
      this.position++;
  }

  private take(character: string): boolean {
    if (this.text[this.position] !== character) return false;
    this.position++;
    return true;
  }

  private symbol(character: string): void {
    this.space();
    if (!this.take(character)) this.invalidJSON();
  }

  private invalidJSON(): never {
    throw new Error("主题文件必须是严格的 JSON 对象。");
  }
}

export function parseThemeFile(text: string): ThemeFile {
  if (typeof text !== "string") throw new Error("主题文件必须是字符串。");
  if (text.length > maximumBytes)
    throw new Error("主题文件不能超过 65536 字节。");
  checkUnicode(text);
  return new ThemeFileParser(text).parse();
}
