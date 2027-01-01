#!/usr/bin/env bun
// Keep native assets reproducible from the same packages and CSS as the Web UI.
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createHash } from 'node:crypto';
import { labMix } from './css-lab.mjs';
import { generateDesignTokens, paletteHex, readPaletteModel } from '../../tools/generate-design-tokens.mjs';
import { hasSharedTranslation, appearanceSettingsTextKeys, themeEditorTextKeys } from './shared-ui-text.mjs';
import { generateAppearanceSettings, readAppearanceSettings } from './appearance-settings.mjs';
import { generateThemeEditor } from './theme-editor.mjs';
import { chartPaletteOutputs, readChartPalette } from '../../tools/chart-palette.mjs';
import { VoiceMessageIcon } from '../../web/src/voice-message-icon.tsx';
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const require = createRequire(path.join(root, 'web/package.json'));
const React = require('react');
const { renderToStaticMarkup } = require('react-dom/server');
const lucide = { ...require('lucide-react'), VoiceMessageIcon };
const check = process.argv.includes('--check');
// Text-only tasks can avoid rewriting unrelated shared icon/style assets.
const textOnly = process.argv.includes('--text-only');
// 完整同步复用唯一排版/色板生成入口；纯文字任务仍保持原有 scoped 范围。
if (!textOnly) {
  generateDesignTokens({ root, check });
  generateAppearanceSettings({ root, check });
  generateThemeEditor({ root, check });
}
// A text task may also add one shared icon without rewriting other assets.
const textIcon = process.argv.find(arg => arg.startsWith('--icon='))?.slice('--icon='.length);
const generated = [];
function write(relative, contents) {
  if (textOnly && relative !== 'android/app/src/main/java/com/cloudgeek/spool/android/NativeText.java'
      && !(textIcon && (relative === 'android/app/src/main/java/com/cloudgeek/spool/android/NativeIcons.java'
        || relative === `android/app/src/main/res/drawable/web_icon_${textIcon}.xml`))) return;
  const target = path.join(root, relative);
  generated.push(relative);
  if (check) {
    if (!fs.existsSync(target) || fs.readFileSync(target, 'utf8') !== contents)
      throw new Error(`Web/native asset drift: ${relative}. Run bun android/tools/sync-web-ui.mjs`);
  } else {
    fs.mkdirSync(path.dirname(target), { recursive: true });
    if (!fs.existsSync(target) || fs.readFileSync(target, 'utf8') !== contents)
      fs.writeFileSync(target, contents);
  }
}
if (!textOnly) for (const [relative, contents] of Object.entries(chartPaletteOutputs(readChartPalette({root})))) write(relative, contents);
const icons = {
  menu:'Menu', close:'X', back:'ArrowLeft', send:'ArrowUp', stop:'Square', arrow_down:'ArrowDown', arrow_up:'ArrowUp',
  more:'Ellipsis', grip_vertical:'GripVertical', list_end:'ListEnd', corner_down_right:'CornerDownRight', pencil:'Pencil', archive:'Archive', trash:'Trash2', pin:'Pin', pin_off:'PinOff',
  files_close:'PanelRightClose', file:'File', info:'Info', folder_git:'FolderGit2', git_branch:'GitBranch', git_commit:'GitCommitHorizontal', tag:'Tag',
  plus:'Plus', square_pen:'SquarePen', folder:'Folder', folder_open:'FolderOpen', files:'PanelRightOpen', file_list:'FolderTree',
  project_folder:'Folder', project_folder_open:'FolderOpen', columns:'Columns3', hash:'Hash', audio_lines:'AudioLines', list_todo:'ListTodo', list_tree:'ListTree',messages_square:'MessagesSquare',
  people:'Users', user_plus:'UserPlus', attach:'Paperclip', bell:'Bell', settings:'Settings2', settings_gear:'Settings', file_text:'FileText', clipboard_list:'ClipboardList', play:'Play', pause:'Pause', mic:'Mic',
  voice_message:'VoiceMessageIcon', voice_play:'Play', voice_pause:'Pause',
  file_code:'FileCode2', chevron_down:'ChevronDown', chevron_up:'ChevronUp',
  chevron_left:'ChevronLeft', chevron_right:'ChevronRight', download:'Download', upload:'Upload', log_out:'LogOut', key_round:'KeyRound', scan_qr_code:'ScanQrCode',
  monitor:'Monitor', monitor_up:'MonitorUp', smartphone:'Smartphone', palette:'Palette', sun:'Sun', moon:'Moon', check:'Check', command:'Command',
  copy:'Copy', split:'Split', clipboard_paste:'ClipboardPaste', code_xml:'CodeXml', eye:'Eye', mouse_pointer_click:'MousePointerClick', triangle_alert:'TriangleAlert', circle_alert:'CircleAlert', circle_check:'CircleCheck', circle_x:'CircleX', shield_check:'ShieldCheck', shield_question:'ShieldQuestion',
  message:'MessageCircle', search:'Search', refresh:'RefreshCw', repeat:'Repeat', spinner:'LoaderCircle', plug:'Plug',
  brain:'Brain', wrench:'Wrench', workflow:'Workflow', bot:'Bot', terminal:'Terminal', globe:'Globe', list:'List', image:'Image',
  book_open:'BookOpen', history:'History', file_pen:'FilePenLine', file_plus:'FilePlus2', file_x:'FileX2', crosshair:'Crosshair', arrow_up_right:'ArrowUpRight',
  goal:'Goal', lightbulb:'Lightbulb', minimize_2:'Minimize2', bug:'Bug', repeat_2:'Repeat2', scan_search:'ScanSearch', package:'Package', command_terminal:'Terminal',
  keyboard:'Keyboard', pan:'Move', minus:'Minus', fit:'Scan', maximize_2:'Maximize2', fullscreen:'Maximize', fullscreen_exit:'Minimize',
  code:'Code', panels_top_left:'PanelsTopLeft', accessibility:'Accessibility',
  escape:'CornerUpLeft', tab:'ArrowRightToLine', alt:'Option', shift:'ArrowBigUp', arrow_right:'ArrowRight', external_link:'ExternalLink', github:'Github',
};
function attrs(source) {
  return Object.fromEntries([...source.matchAll(/([\w:-]+)="([^"]*)"/g)].map(m => [m[1], m[2]]));
}
function geometry(tag, a) {
  const n = (key, fallback = 0) => +(a[key] ?? fallback);
  if (tag === 'path') return a.d;
  if (tag === 'line') return `M${n('x1')} ${n('y1')}L${n('x2')} ${n('y2')}`;
  if (tag === 'circle' || tag === 'ellipse') {
    const x = n('cx'), y = n('cy'), rx = n('rx', n('r')), ry = n('ry', n('r'));
    return `M${x-rx} ${y}a${rx} ${ry} 0 1 0 ${rx*2} 0a${rx} ${ry} 0 1 0 ${-rx*2} 0Z`;
  }
  if (tag === 'polyline' || tag === 'polygon') return `M${a.points.trim().replace(/\s+/g, ' ')}${tag === 'polygon' ? 'Z' : ''}`;
  if (tag === 'rect') {
    const x=n('x'), y=n('y'), w=n('width'), h=n('height'), r=n('rx');
    return `M${x+r} ${y}h${w-r*2}a${r} ${r} 0 0 1 ${r} ${r}v${h-r*2}a${r} ${r} 0 0 1 ${-r} ${r}h${r*2-w}a${r} ${r} 0 0 1 ${-r} ${-r}v${r*2-h}a${r} ${r} 0 0 1 ${r} ${-r}Z`;
  }
  throw new Error(`Unsupported SVG geometry: ${tag}`);
}
const escape = v => String(v).replaceAll('&','&amp;').replaceAll('"','&quot;').replaceAll('<','&lt;');
// SVG permits adjacent arc flags (e.g. 013.04); Android's parser requires separators.
function normalizePath(source) {
  const counts={m:2,l:2,h:1,v:1,c:6,s:4,q:4,t:2,a:7,z:0};
  let at=0, command='', index=0;
  const result=[];
  while(at<source.length) {
    if(/[\s,]/.test(source[at])) { at++; continue; }
    if(/[a-df-z]/i.test(source[at])) {
      command=source[at++]; index=0; result.push(command); continue;
    }
    if(!(command.toLowerCase() in counts) || counts[command.toLowerCase()]===0)
      throw new Error(`Invalid SVG path at ${at}`);
    if(command.toLowerCase()==='a' && (index===3 || index===4)) {
      if(!/[01]/.test(source[at]))throw new Error('Invalid SVG arc flag');
      result.push(source[at++]);
    } else {
      const number=source.slice(at).match(/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?/i);
      if(!number)throw new Error(`Invalid SVG number at ${at}`);
      result.push(number[0]); at+=number[0].length;
    }
    index=(index+1)%counts[command.toLowerCase()];
  }
  return result.join(' ');
}
function vector(svg, filled=false, stroked=!filled) {
  const [svgTag] = svg.match(/<svg[^>]*>/) || [];
  if (!svgTag) throw new Error('Missing SVG root');
  const parent=attrs(svgTag);
  const paths=[...svg.matchAll(/<(path|circle|ellipse|line|polyline|polygon|rect)\b([^>]*?)(?:\/?>)/g)].map(m => {
    const a=attrs(m[2]);
    if (a.transform) throw new Error('SVG transforms must be explicitly converted');
    return `    <path android:pathData="${escape(normalizePath(geometry(m[1],a)))}" android:fillColor="${filled ? '#FF000000' : '@android:color/transparent'}"${a.opacity ? ` android:fillAlpha="${a.opacity}"` : ''} android:fillType="${parent['fill-rule']==='evenodd' || a['fill-rule']==='evenodd' ? 'evenOdd' : 'nonZero'}"${!stroked ? '' : ` android:strokeColor="#FF000000" android:strokeWidth="${parent['stroke-width'] || 2}" android:strokeLineCap="round" android:strokeLineJoin="round"`} />`;
  });
  if (!paths.length) throw new Error('Missing SVG geometry');
  const box=(parent.viewBox||'0 0 24 24').split(/\s+/);
  return `<?xml version="1.0" encoding="utf-8"?>\n<!-- Generated by android/tools/sync-web-ui.mjs. Do not approximate SVG paths. -->\n<vector xmlns:android="http://schemas.android.com/apk/res/android" android:width="24dp" android:height="24dp" android:viewportWidth="${box[2]}" android:viewportHeight="${box[3]}">\n${paths.join('\n')}\n</vector>\n`;
}
for (const [key,name] of Object.entries(icons))
  write(`android/app/src/main/res/drawable/web_icon_${key}.xml`, vector(renderToStaticMarkup(React.createElement(lucide[name],
    key.startsWith('project_') ? {strokeWidth:1.4} : ['brain','wrench','workflow','bot','terminal','globe','list','book_open','file_pen','file_plus','file_x'].includes(key) ? {strokeWidth:1.6} : {})), ['stop','voice_play','voice_pause'].includes(key), !['voice_play','voice_pause'].includes(key)));
for (const name of ['Codex','Claude','MCP','Antigravity','DeepSeek']) {
  const source=path.join(root,`web/node_modules/@lobehub/icons/es/${name}/components`);
  const module=fs.existsSync(path.join(source,'Mono.mjs')) ? 'Mono.mjs' : 'Mono.js';
  const { default: Icon }=await import(pathToFileURL(path.join(source,module)).href);
  write(`android/app/src/main/res/drawable/web_icon_${name.toLowerCase()}.xml`,vector(renderToStaticMarkup(React.createElement(Icon)),true));
  icons[name.toLowerCase()]=name;
}
const {SVGSpriteSheet}=await import(pathToFileURL(path.join(root,'web/node_modules/@pierre/diffs/dist/sprite.js')).href);
for(const name of ['symbol-added','symbol-deleted','symbol-modified','symbol-moved','arrow-right-short']) {
 const symbol=[...SVGSpriteSheet.matchAll(/<symbol\b([^>]*)>([\s\S]*?)<\/symbol>/g)].find(m=>attrs(m[1]).id===`diffs-icon-${name}`);
 if(!symbol)throw new Error(`Missing Pierre icon: ${name}`);
 const key='diff_'+name.replaceAll('-','_');
 write(`android/app/src/main/res/drawable/web_icon_${key}.xml`,vector(`<svg viewBox="${attrs(symbol[1]).viewBox}">${symbol[2]}</svg>`,true));
 icons[key]=name;
}
const treeSource=fs.readFileSync(path.join(root,'web/node_modules/@pierre/trees/dist/builtInIcons.js'),'utf8');
const tree=await import('data:text/javascript;base64,'+Buffer.from(treeSource+'\nexport { BUILT_IN_FILE_NAME_TOKENS, BUILT_IN_FILE_EXTENSION_TOKENS, STANDARD_TIER_TOKENS };').toString('base64'));
for(const symbol of tree.getBuiltInSpriteSheet('standard').matchAll(/<symbol\b([^>]*)>([\s\S]*?)<\/symbol>/g)) {
 const attributes=attrs(symbol[1]),key='tree_'+attributes.id.replace(/^file-tree-(?:builtin-|icon-)/,'').replaceAll('-','_');
 write(`android/app/src/main/res/drawable/web_icon_${key}.xml`,vector(`<svg viewBox="${attributes.viewBox}">${symbol[2]}</svg>`,true));
 icons[key]=key;
}
const treeMap=map=>Object.entries(map).filter(([,token])=>tree.STANDARD_TIER_TOKENS.has(token));
const javaCases=map=>treeMap(map).map(([key,token])=>`            case ${JSON.stringify(key.toLowerCase())}: return "tree-${token}";`).join('\n');
write('android/app/src/main/java/com/cloudgeek/spool/android/NativeTreeIcons.java',`package com.cloudgeek.spool.android;\n\n/** Generated from Pierre Trees' standard icon resolver and exact SVG sprite. */\nfinal class NativeTreeIcons {\n    static String file(String path) {\n        String name = path.substring(path.lastIndexOf('/') + 1).toLowerCase(java.util.Locale.ROOT);\n        switch (name) {\n${javaCases(tree.BUILT_IN_FILE_NAME_TOKENS)}\n            default: break;\n        }\n        for (int dot = name.indexOf('.'); dot >= 0; dot = name.indexOf('.', dot + 1)) {\n            switch (name.substring(dot + 1)) {\n${javaCases(tree.BUILT_IN_FILE_EXTENSION_TOKENS)}\n                default: break;\n            }\n        }\n        return "tree-default";\n    }\n}\n`);
write('android/app/src/main/java/com/cloudgeek/spool/android/NativeIcons.java', `package com.cloudgeek.spool.android;\n\nimport android.content.Context;\nimport android.graphics.drawable.Drawable;\n\n/** Generated from shared Web icons; see android/THIRD_PARTY_NOTICES. */\nfinal class NativeIcons {\n    static Drawable drawable(Context context, String name, int color, int size) {\n        int resource;\n        switch (name.replace('-', '_')) {\n${Object.keys(icons).map(key => `            case "${key}": resource = R.drawable.web_icon_${key}; break;`).join('\n')}\n            default: throw new IllegalArgumentException("Unknown Web icon: " + name);\n        }\n        Drawable icon = context.getDrawable(resource).mutate();\n        icon.setTint(color);\n        icon.setBounds(0, 0, size, size);\n        return icon;\n    }\n}\n`);
// Same validated model as palette.css/palette.ts/WebPalette, including dark inheritance.
const model=readPaletteModel({root});
const derivationPalette=variables=>Object.fromEntries(['--color-primary','--elevated']
  .map(name=>[name,paletteHex(variables,name)]));
const light=derivationPalette(model.light),dark=derivationPalette(model.dark);
function argb(value) {
  let s=value.slice(1);
  if(s.length===3||s.length===4)s=[...s].map(c=>c+c).join('');
  return `0x${s.length===8?s.slice(6)+s.slice(0,6):'ff'+s}`;
}
const peopleMixes={selection:.09,own:.11};
write('android/app/src/main/java/com/cloudgeek/spool/android/NativePeoplePalette.java',`package com.cloudgeek.spool.android;

/** 从 Web people-chat sRGB 混色生成；运行时使用有效色板，不缓存经典亮暗值。 */
final class NativePeoplePalette {
${[...Object.keys(peopleMixes),'border'].map(key=>`    final int ${key};`).join('\n')}
    NativePeoplePalette(boolean dark) {
        this(new WebPalette(dark));
    }
    NativePeoplePalette(WebPalette palette) {
        this(palette, false);
    }
    NativePeoplePalette(NativeAppearanceSnapshot snapshot) {
        this(snapshot.palette, snapshot.moreContrast);
    }
    private NativePeoplePalette(WebPalette palette, boolean moreContrast) {
        double target = moreContrast ? NativePaletteRules.enhancedTextContrast : NativePaletteRules.minimumTextContrast;
${Object.entries(peopleMixes).map(([key,amount])=>`        ${key} = mix(palette, ${amount}, palette.${key === 'selection' ? 'primary' : 'text'}, target);`).join('\n')}
        border = (palette.primary & 0x00ffffff) | 0x2e000000;
    }
    private static String hex(int color) {
        return String.format(java.util.Locale.ROOT, "#%06X", color & 0xffffff);
    }
    private static int mix(WebPalette palette, double amount, int ink, double target) {
        for (double factor : new double[] {1, 0.5}) {
            String background = NativePaletteColor.mixColor(hex(palette.elevated), hex(palette.primary), amount * factor);
            if (NativePaletteColor.contrastRatio(hex(ink), background) >= target)
                return 0xff000000 | (int) Long.parseLong(background.substring(1), 16);
        }
        return palette.elevated;
    }
}
`);
function diffPalette(dark) {
 const theme=JSON.parse(fs.readFileSync(path.join(root,`web/node_modules/@pierre/theme/themes/pierre-${dark?'dark':'light'}.json`),'utf8')).colors;
 const bg=theme['editor.background'],fg=theme['editor.foreground'],added=theme['gitDecoration.addedResourceForeground'],deleted=theme['gitDecoration.deletedResourceForeground'];
 const mixer=dark?'#ffffff':'#000000';
 const additionBg=labMix(bg,added,dark?.8:.88),deletionBg=labMix(bg,deleted,dark?.8:.88);
 const over=(fg,bg,alpha)=>'#'+[0,1,2].map(i=>Math.round(parseInt(fg.slice(1+i*2,3+i*2),16)*alpha+parseInt(bg.slice(1+i*2,3+i*2),16)*(1-alpha)).toString(16).padStart(2,'0')).join('');
 return {bg,fg,added,deleted,modified:theme['gitDecoration.modifiedResourceForeground'],number:labMix(fg,bg,.65),
  additionBg,deletionBg,additionEmphasis:over(added,additionBg,dark?.2:.15),deletionEmphasis:over(deleted,deletionBg,dark?.2:.15),
  additionGutter:labMix(bg,added,dark?.85:.91),deletionGutter:labMix(bg,deleted,dark?.85:.91),
  buffer:labMix(bg,mixer,.92),separator:labMix(bg,mixer,dark?.85:.96)};
}
const diffLight=diffPalette(false),diffDark=diffPalette(true);
const sourcePalette=isDark=>{
 const css=isDark?dark:light;
 const colors=diffPalette(isDark),bg=css['--elevated'],primary=css['--color-primary'];
 return {foreground:colors.fg,selection:labMix(bg,primary,isDark?.75:.82),gutterSelection:labMix(bg,primary,isDark?.6:.75),selectedNumber:labMix(colors.modified,isDark?'#ffffff':'#000000',isDark?.75:.65)};
};
const sourceLight=sourcePalette(false),sourceDark=sourcePalette(true);
const sourceTheme = { foreground: 'theme.text', selection: 'theme.selected', gutterSelection: 'theme.selected', selectedNumber: 'theme.primary' };
write('android/app/src/main/java/com/cloudgeek/spool/android/NativeSourcePalette.java',`package com.cloudgeek.spool.android;

/** Generated from Web FileSource overrides and Pierre CSS Lab selection mixes. */
final class NativeSourcePalette {
${Object.keys(sourceLight).map(key=>`    final int ${key};`).join('\n')}
    NativeSourcePalette(boolean dark) { this(dark, null); }
    NativeSourcePalette(boolean dark, WebPalette theme) {
${Object.keys(sourceLight).map(key=>`        ${key} = theme != null ? ${sourceTheme[key]} : (dark ? ${argb(sourceDark[key])} : ${argb(sourceLight[key])});`).join('\n')}
    }
}
`);
const diffTheme = { bg: 'theme.input', fg: 'theme.text', number: 'theme.muted',
  additionBg: 'mix(bg, added, dark ? .8 : .88)', deletionBg: 'mix(bg, deleted, dark ? .8 : .88)',
  additionEmphasis: 'androidx.core.graphics.ColorUtils.blendARGB(additionBg, added, dark ? .2f : .15f)',
  deletionEmphasis: 'androidx.core.graphics.ColorUtils.blendARGB(deletionBg, deleted, dark ? .2f : .15f)',
  additionGutter: 'mix(bg, added, dark ? .85 : .91)', deletionGutter: 'mix(bg, deleted, dark ? .85 : .91)',
  buffer: 'theme.soft', separator: 'theme.soft' };
write('android/app/src/main/java/com/cloudgeek/spool/android/NativeDiffPalette.java',`package com.cloudgeek.spool.android;

/** Generated from Pierre's pinned Web themes and CSS Lab color mixes. */
final class NativeDiffPalette {
${Object.keys(diffLight).map(key=>`    final int ${key};`).join('\n')}
    NativeDiffPalette(boolean dark) { this(dark, null); }
    NativeDiffPalette(boolean dark, WebPalette theme) {
${Object.keys(diffLight).map(key=>`        ${key} = ${diffTheme[key] ? `theme != null ? ${diffTheme[key]} : ` : ''}(dark ? ${argb(diffDark[key])} : ${argb(diffLight[key])});`).join('\n')}
    }
    // CSS Color 4 使用 D50 Lab，而非 Android ColorUtils 的 D65 Lab。
    private static final double[][] RGB_TO_XYZ = {{.4123907992659595,.357584339383878,.1804807884018343},{.2126390058715104,.715168678767756,.0721923153607337},{.0193308187155919,.119194779794626,.9505321522496607}};
    private static final double[][] XYZ_TO_RGB = {{3.2409699419045226,-1.537383177570094,-.4986107602930034},{-.9692436362808796,1.8759675015077202,.0415550574071756},{.0556300796969937,-.2039769588889765,1.0569715142428786}};
    private static final double[][] TO_D50 = {{1.0479298208405488,.0229467933410191,-.0501922295431356},{.0296278156881593,.990434484573249,-.0170738250293851},{-.0092430581525912,.0150551448965779,.7518742814281371}};
    private static final double[][] TO_D65 = {{.9554734527042182,-.0230985368742614,.0632593086610217},{-.0283697069632081,1.0099954580058226,.021041398966943},{.0123140016883199,-.0205076964334779,1.3303659366080753}};
    private static final double[] WHITE = {.3457/.3585,1,(1-.3457-.3585)/.3585};
    private static final double EPSILON = 216.0/24389, KAPPA = 24389.0/27;
    private static double[] multiply(double[][] matrix, double[] vector) {
        double[] result = new double[3];
        for (int row = 0; row < 3; row++) for (int col = 0; col < 3; col++) result[row] += matrix[row][col] * vector[col];
        return result;
    }
    private static double[] lab(int color) {
        double[] rgb = {((color >> 16) & 255)/255.0, ((color >> 8) & 255)/255.0, (color & 255)/255.0};
        for (int i = 0; i < 3; i++) rgb[i] = rgb[i] <= .04045 ? rgb[i]/12.92 : Math.pow((rgb[i]+.055)/1.055, 2.4);
        double[] f = multiply(TO_D50, multiply(RGB_TO_XYZ, rgb));
        for (int i = 0; i < 3; i++) { double value = f[i]/WHITE[i]; f[i] = value > EPSILON ? Math.cbrt(value) : (KAPPA*value+16)/116; }
        return new double[] {116*f[1]-16,500*(f[0]-f[1]),200*(f[1]-f[2])};
    }
    private static int mix(int first, int second, double firstWeight) {
        double[] a = lab(first), b = lab(second);
        for (int i = 0; i < 3; i++) a[i] = a[i]*firstWeight+b[i]*(1-firstWeight);
        double y = (a[0]+16)/116;
        double[] xyz = {y+a[1]/500,y,y-a[2]/200};
        for (int i = 0; i < 3; i++) { double cube = Math.pow(xyz[i],3); xyz[i] = (cube > EPSILON ? cube : (116*xyz[i]-16)/KAPPA)*WHITE[i]; }
        double[] rgb = multiply(XYZ_TO_RGB, multiply(TO_D65, xyz));
        int color = 0xff000000;
        for (int i = 0; i < 3; i++) { double value = rgb[i] <= .0031308 ? 12.92*rgb[i] : 1.055*Math.pow(rgb[i],1.0/2.4)-.055;
            color |= (int)Math.round(Math.max(0,Math.min(1,value))*255) << (16-8*i); }
        return color;
    }
}
`);
const english=JSON.parse(fs.readFileSync(path.join(root,'locales/en.json'),'utf8'));
const chinese=JSON.parse(fs.readFileSync(path.join(root,'locales/zh-CN.json'),'utf8'));
const japanese=JSON.parse(fs.readFileSync(path.join(root,'locales/ja.json'),'utf8'));
const catalogs=[english,chinese,japanese];
const nativeSource=path.join(root,'android/app/src/main/java/com/cloudgeek/spool/android');
const textKeys=new Set(['Default','Less','More','The next message creates a new chat with the selected agent and converted context.','Only sending with another agent creates a new chat. The original chat stays unchanged.',
  ...appearanceSettingsTextKeys(readAppearanceSettings({ root })),
  ...themeEditorTextKeys(JSON.parse(fs.readFileSync(path.join(root, 'ui/theme-editor.json'), 'utf8')))]);
// MCP approval status text comes from the server rather than native source literals.
for (const key of [
 'This request uses a form that Spool cannot display yet.',
 'This request contains an unsupported authorization link.',
 'This request requires device verification in the Codex app.',
 'Delegate to a remote agent',
 'Stop a remote agent task',
 'Allow this work item for this turn',
 'Only identical local assignments and rework with the same inputs, workspace, agent and permissions. No messaging, native permissions or background access.',
 'Answer',
]) textKeys.add(key);
// 固定的宿主进展提示来自服务器，不从原生源码字面量提取。
for (const key of [
 'Work has made no substantive progress across two completed rework or review round trips. Change the plan, explain the basis for continuing, or ask the user to decide. The work remains unfinished.',
 'Work still has no substantive progress after the replanning reminder. This turn is handing the unfinished work back to the user. No healthy Worker was stopped and no work or Thread was automatically closed.',
]) textKeys.add(key);
// Wiki API errors also arrive dynamically from the server.
for (const key of [
 'Project plugin is unavailable',
 'This window belongs to another account. Open Wiki again.',
 'Wiki artifacts are incomplete or damaged',
 'Wiki version is unavailable',
 'Wiki response is too large',
 'Enter a question of up to 16000 UTF-16 code units.',
]) textKeys.add(key);
// DSH 原生命令的展示名、说明和参数提示来自服务端目录，不能依赖 UI 字面量扫描。
for (const key of [
 'Permission preset',
 'Feedback',
 'Compact context',
 'Compact older conversation history',
 'This command does not accept arguments.',
 "This command's execution mode is unsupported.",
 'Preparing to compact context…',
 'Compacting context…',
 'Stopping context compaction…',
 'Context compaction completed.',
 'Context compaction failed.',
 'Context compaction stopped.',
 'Context compaction outcome is unknown.',
 'Compacted history could not be confirmed. Reload this chat to check its native history.',
 'Context compaction may have started. Reload this chat to check before trying again.',
 'Switch the permission preset (sandbox mode + approval policy)',
 'Record feedback about this session',
 "[clear|pause]",
 "[<objective>|clear|edit <objective>|pause|resume]",
 "DSH goal currently supports viewing, clear, and pause. Creating, editing, or resuming model work is unavailable.",
 "Goal editing requires a replacement objective.",
 "Invalid native control command",
 "Goal cleared.",
 "Goal completed.",
 "Goal paused.",
 "Goal is blocked.",
 "Goal stopped automatically. Use /goal resume to continue.",
 "Preparing goal control…",
 "Running goal control…",
 "Stopping goal control…",
 "Goal control completed.",
 "Goal control failed.",
 "Goal control stopped before execution.",
 "Goal control outcome is unknown. Reload this chat before trying again.",
 "Goal history could not be confirmed. Reload this chat to check its native history.",
 "Preparing native command…",
 "Native command may have started. Reload this chat to check before trying again.",
 "Native command outcome is unknown.",
 "Native history could not be confirmed. Reload this chat to check its native history.",
 "Set or view the goal for a long-running task",
 "Use the native DSH command endpoint for goal controls",
 "[off|<message>]",
 "Attachments cannot accompany /plan off.",
 "Use the native DSH command endpoint for plan mode controls",
 '[preset]',
 '<text>',
]) textKeys.add(key);
// 会议及 DSH 接口错误来自 Go 响应，不会出现在 Android UI 的字面量扫描中。
for (const file of ['meetings.go', 'meetings_store.go', 'meeting_notes.go', 'meeting_drafts.go', 'meetings_detail_revisions.go', 'meeting_dialogue.go', 'meeting_code_mode.go', 'admin_operations.go', 'dsh.go', 'dsh_commands.go', 'agent_profiles_client.go']) {
 const source=fs.readFileSync(path.join(root,'internal/workspace',file),'utf8');
 for(const match of source.matchAll(/"((?:[^"\\]|\\.)*)"/g)) {
  let key;try{key=JSON.parse('"'+match[1]+'"');}catch{continue;}
  if(hasSharedTranslation(catalogs,key))textKeys.add(key);
 }
}
for(const file of fs.readdirSync(nativeSource).filter(file=>file.endsWith('.java')&&file!=='NativeText.java')) {
 const source=fs.readFileSync(path.join(nativeSource,file),'utf8');
 for(const match of source.matchAll(/\bui\.t\("((?:[^"\\]|\\.)*)"/g))textKeys.add(JSON.parse('"'+match[1]+'"'));
 // Legacy bilingual labels still share Web's Japanese translations when that locale is selected.
 for(const match of source.matchAll(/"((?:[^"\\]|\\.)*)"/g)) {
  let key;try{key=JSON.parse('"'+match[1]+'"');}catch{continue;}
  if(hasSharedTranslation(catalogs,key))textKeys.add(key);
 }
}
// Approval labels arrive dynamically from the native provider adapters.
for (const file of ['approval_protocol.go','codex_permissions.go','claude_approval.go','claude_dialog.go','codex_elicitation.go']) {
 const source=fs.readFileSync(path.join(root,'internal/agent',file),'utf8');
 for(const match of source.matchAll(/"((?:[^"\\]|\\.)*)"/g)) {
  let key;try{key=JSON.parse('"'+match[1]+'"');}catch{continue;}
  if(hasSharedTranslation(catalogs,key))textKeys.add(key);
 }
}
for(const key of textKeys)if(!hasSharedTranslation(catalogs,key))throw new Error(`Missing shared UI translation: ${key}`);
// Keep generated methods below the JVM 64 KiB bytecode limit as native UI grows.
function localeMethods(name,catalog,keys=[...textKeys]) {
 const sorted=keys.sort(),chunks=[];for(let index=0;index<sorted.length;index+=200)chunks.push(sorted.slice(index,index+200));
 const lookup=`    private static String ${name}(String key) {\n        String value;\n${chunks.map((_,index)=>`        if ((value = ${name}${index}(key)) != null) return value;`).join("\n")}\n        return key;\n    }\n`;
 return lookup+chunks.map((keys,index)=>`    private static String ${name}${index}(String key) {\n        switch (key) {\n${keys.map(key=>`            case ${JSON.stringify(key)}: return ${JSON.stringify(catalog[key])};`).join("\n")}\n            default: return null;\n        }\n    }\n`).join("\n");
}
write("android/app/src/main/java/com/cloudgeek/spool/android/NativeText.java",`package com.cloudgeek.spool.android;\n\n/** Generated from the Web locale catalogs for native components. */\nfinal class NativeText {\n    static String translate(String key, String locale, Object... pairs) {\n        String value = locale.equals("zh-CN") ? chinese(key) : locale.equals("ja") ? japanese(key) : english(key);\n        for (int i = 0; i + 1 < pairs.length; i += 2) value = value.replace("{" + pairs[i] + "}", String.valueOf(pairs[i + 1]));\n        return value;\n    }\n${localeMethods("chinese",chinese)}\n${localeMethods("japanese",japanese)}\n${localeMethods("english",english,[...textKeys].filter(key=>english[key]!==key))}}\n`);
// Golden vectors verify the official Go renderer against the exact Web versions.
const avatarNames=['clay','pixel-art','croodles','lorelei','notionists','toon-head','voxel-art','thumbs','bottts','bottts-neutral','pixelbot','voxel-bot'];
const avatarDefinitions=Object.fromEntries(avatarNames.map(name=>[name,JSON.parse(fs.readFileSync(require.resolve(`@dicebear/styles/${name}.json`),'utf8'))]));
write('web/src/avatar-meta.ts',`// Generated from the pinned DiceBear styles by android/tools/sync-web-ui.mjs.\nexport const avatarMetadata = ${JSON.stringify(Object.fromEntries(avatarNames.map(name=>[name,avatarDefinitions[name].meta])),null,2)} as const;\n`);
const avatarLabels=['Clay','Pixel Art','Croodles','Lorelei','Notionists','Toon Head','Voxel Art','Thumbs','Bottts','Bottts Neutral','Pixelbot','Voxel Bot'];
write('android/app/src/main/java/com/cloudgeek/spool/android/NativeAvatarCatalog.java',`package com.cloudgeek.spool.android;\n\n/** Generated from the same pinned art definitions as Web avatar metadata. */\nfinal class NativeAvatarCatalog {\n    static final String[] STYLES = {${avatarNames.map(JSON.stringify).join(', ')}};\n    static final String[] LABELS = {${avatarLabels.map(JSON.stringify).join(', ')}};\n    static final String[][] CREDITS = {\n${avatarNames.map(name=>`        {${['source','creator','license'].flatMap(key=>[avatarDefinitions[name].meta[key].name,avatarDefinitions[name].meta[key].url]).map(JSON.stringify).join(', ')}}`).join(',\n')}\n    };\n    static int index(String style) {\n        for (int i = 0; i < STYLES.length; i++) if (STYLES[i].equals(style)) return i;\n        return -1;\n    }\n}\n`);
const {Avatar,Style}=await import(pathToFileURL(require.resolve('@dicebear/core')).href);
const avatarFixtures=[];
for(const name of avatarNames)for(const seed of ['Mobile user','spool:1','\u539f\u751f\ud83e\udd16']) {
 const svg=new Avatar(new Style(avatarDefinitions[name]),{seed,size:96,backgroundColor:['dbe8d2','f2d5c8','e8dfb4','cce2e5','d8dded']}).toString();
 avatarFixtures.push({name,seed,sha256:createHash('sha256').update(svg).digest('hex'),svg});
}
write('internal/avatar/testdata/web-fixtures.json',JSON.stringify(avatarFixtures,null,2)+'\n');
const notices = `Native vectors are generated from the Web client's installed dependencies; avatars are generated locally with the bundled Go DiceBear engine.\n\nLucide (lucide-react)\n\n${fs.readFileSync(require.resolve('lucide-react/package.json').replace('package.json','LICENSE'),'utf8')}\n\nLobeHub icons (Codex, Claude, MCP, Antigravity, DeepSeek)\n\n${fs.readFileSync(path.join(root,'web/node_modules/@lobehub/icons/LICENSE'),'utf8')}\n\nDiceBear core (MIT)\n\n${fs.readFileSync(path.join(path.dirname(require.resolve('@dicebear/core')),'../LICENSE'),'utf8')}\n\nAvatar art attribution (unmodified definitions):\n${avatarNames.map(name=>`${name}: ${avatarDefinitions[name].meta.license.text}`).join('\n')}\n\nCommonMark Java: BSD 2-Clause, https://github.com/commonmark/commonmark-java\n\n${fs.readFileSync(path.join(root,'android/licenses/CommonMark.txt'),'utf8')}\nAndroidSVG 1.4 by Paul LeBeau: Apache 2.0, https://github.com/BigBadaboom/androidsvg\nAndroidX ExifInterface 1.4.1 by The Android Open Source Project: Apache 2.0, https://developer.android.com/jetpack/androidx/releases/exifinterface\nAndroidX Core 1.17.0 (NestedScrollView) by The Android Open Source Project: Apache 2.0, https://developer.android.com/jetpack/androidx/releases/core\n\n${fs.readFileSync(path.join(root,'android/licenses/Apache-2.0.txt'),'utf8')}\n`;
let allNotices=notices+`\nPierre file-diff and file-tree icons and themes: @pierre/diffs, @pierre/trees and @pierre/theme, Apache 2.0.\nNativePatch and NativePatchView are native adaptations of the Web display-only patch parser and file-diff presentation, not the JavaScript renderer. NativeTreeIcons uses the original standard-tier file-tree sprite and filename/extension mappings. NativeMiddleTruncate adapts Pierre Trees OverflowText extension splitting and CSS segment/marker behavior in Java; NativeTreeRow adapts the original row highlight and focus ink. NativeFileOrder adapts Pierre Trees natural ASCII-digit token ordering and UTF-16/case tie breaks in Java. No JavaScript renderer is included.\n\n${fs.readFileSync(path.join(root,'web/node_modules/@pierre/diffs/LICENSE.md'),'utf8')}\n\nPierre Trees license:\n\n${fs.readFileSync(path.join(root,'web/node_modules/@pierre/trees/LICENSE.md'),'utf8')}\n`;
allNotices += `\nChromium/Blink search-cancel PNG resources (unmodified): normal/pressed, light/dark. Source paths and SHA256/git-blob identities are recorded in android/licenses/chromium-search-cancel.json. Chromium Authors, BSD 3-Clause.\n\n${fs.readFileSync(path.join(root,'android/licenses/Chromium.txt'),'utf8')}\n`;
allNotices += `\njsdiff (diff package): BSD 3-Clause. NativeWordDiff adapts the word-with-space tokenizer and Myers path tie-breaking; NativeDiffLayout adapts Pierre's bounded similarity alignment. These are Java implementations, not bundled JavaScript runtimes.\n\n${fs.readFileSync(path.join(root,'web/node_modules/diff/LICENSE'),'utf8')}\n`;
allNotices += `\nNative syntax uses the original installed Shiki TextMate grammars and Pierre themes, not a JavaScript runtime. Shiki/@shikijs/langs 4.5.0: MIT.\n\n${fs.readFileSync(path.join(root,'web/node_modules/@shikijs/langs/LICENSE'),'utf8')}\nTextMate upstream attribution (Microsoft):\n\n${fs.readFileSync(path.join(root,'web/node_modules/@shikijs/vscode-textmate/LICENSE.md'),'utf8')}\nEclipse TM4E core 0.14.1: EPL-2.0 with original MIT adaptations. Modified logging/regex adapters and rebuild recipe are distributed in android/textmate and android/tools/prepare-textmate.mjs. Original source: https://github.com/eclipse-tm4e/tm4e/tree/0.14.1\n\n${fs.readFileSync(path.join(root,'android/licenses/TM4E.txt'),'utf8')}\n${fs.readFileSync(path.join(root,'android/licenses/EPL-2.0.txt'),'utf8')}\nOniguruma 6.9.10: BSD 2-Clause, statically linked with the Spool JNI bridge.\n\n${fs.readFileSync(path.join(root,'android/licenses/Oniguruma.txt'),'utf8')}\nGson 2.13.1 (Google Inc.) and SnakeYAML Engine 2.9 (SnakeYAML authors): Apache 2.0; full Apache text is included above.\n`;
write('android/THIRD_PARTY_NOTICES',allNotices);
write('android/app/src/main/assets/third-party-notices.txt',allNotices);
const logo='android/app/src/main/res/drawable-nodpi/spool_logo.png';
if (check) {
  if(!fs.readFileSync(path.join(root,logo)).equals(fs.readFileSync(path.join(root,'web/public/logo.png'))))throw new Error('Web/native logo drift');
} else fs.copyFileSync(path.join(root,'web/public/logo.png'),path.join(root,logo));
console.log(`${check?'Verified':'Synchronized'} ${generated.length} Web/native assets.`);
