// Run cross-compiled Linux binaries on an owned display in an authenticated Box.
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdir, readFile, rename, rmdir, unlink, writeFile } from "node:fs/promises";
import path from "node:path";

function command(executable, args, { input, ...options } = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(executable, args, {
      ...options,
      stdio: ["pipe", "pipe", "pipe"],
    });
    const stdout = [],
      stderr = [];
    child.stdout.on("data", (chunk) => stdout.push(chunk));
    child.stderr.on("data", (chunk) => stderr.push(chunk));
    child.on("error", reject);
    child.stdin.on("error", (error) => {
      if (error.code !== "EPIPE") reject(error);
    });
    child.stdin.end(input);
    child.on("close", (code) =>
      resolve({
        code,
        stdout: Buffer.concat(stdout).toString(),
        stderr: Buffer.concat(stderr).toString(),
      }),
    );
  });
}

function runRoot(task) {
  const run = process.env.SPOOL_RUN_ROOT;
  if (!run) throw new Error("Run through sh tools/run.sh");
  if (!/^[a-z][a-z0-9-]*$/.test(task)) throw new Error("Invalid task name");
  return run;
}

async function crossBuild(run, name, args, packagePath) {
  const binary = path.join(run, name);
  const result = await command("go", [...args, "-o", binary, packagePath], {
    env: { ...process.env, GOOS: "linux", GOARCH: "amd64", CGO_ENABLED: "0" },
  });
  if (result.code !== 0)
    throw new Error(
      result.stderr || result.stdout || `go exited ${result.code}`,
    );
  return readFile(binary);
}

export async function runBoxCleanups(cleanups) {
  const errors = [];
  for (const cleanup of cleanups.reverse()) {
    try { await cleanup(); }
    catch (error) { errors.push(error?.stack || String(error)); }
  }
  return errors;
}

// A closed child is not proof that its descendants are gone. The signal
// callback returns false only if the entire owned group no longer exists.
export async function stopLinuxProcessGroup(signal, delay, now = Date.now) {
  if (!signal("SIGTERM")) return;
  async function wait(timeout) {
    const deadline = now() + timeout;
    while (signal(0)) {
      if (now() >= deadline) return false;
      await delay(50);
    }
    return true;
  }
  if (await wait(2_000)) return;
  if (signal("SIGKILL") && !(await wait(1_000))) {
    throw new Error("Owned process group did not stop");
  }
}

// Only this fixed runner and the compiled binary (plus an optional Go-test
// fixture) cross the Box connection. No checkout or app/agent data is copied.
const remoteRunner = `const runBoxCleanups = ${runBoxCleanups};\nconst stopLinuxProcessGroup = ${stopLinuxProcessGroup};\n` + String.raw`
const fs = require('node:fs/promises');
const {constants,writeSync} = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const {spawn} = require('node:child_process');
const config = JSON.parse(process.argv[2]);
const children = new Set(), cleanups = [], payloads = {};
const report = {platform:process.platform, arch:process.arch};
const delay = ms => new Promise(resolve => setTimeout(resolve,ms));
let run, interrupted;
for(const signal of ['SIGHUP','SIGINT','SIGTERM']) process.once(signal,()=>{
  interrupted=Error('Interrupted by '+signal);
  for(const child of children) child.signal('SIGTERM');
  if(!process.stdin.readableEnded) process.stdin.destroy(interrupted);
});
process.stdin.on('error',()=>{});
process.umask(0o077);

function start(cmd,args,env,{cwd=run,extraStdio=[]}={}) {
  if(interrupted) throw interrupted;
  // Detached process groups let us stop a whole owned session, including D-Bus
  // and helpers, without touching existing Box desktop or audio processes.
  const child=spawn(cmd,args,{cwd,env,detached:true,stdio:['ignore','pipe','pipe',...extraStdio]});
  const out=[],err=[];
  const owned={
    child,
    signal(name) {
      if(!child.pid) return false;
      try { process.kill(-child.pid,name); return true; }
      catch(e) { if(e.code==='ESRCH') return false; throw e; }
    },
    stdout:()=>Buffer.concat(out),
    stderr:()=>Buffer.concat(err).toString(),
    log:()=>Buffer.concat([...out,...err]).toString(),
  };
  owned.closed=new Promise(resolve=>{
    child.on('error',error=>err.push(Buffer.from(error.message+'\n')));
    child.on('close',(code,signal)=>resolve({code,signal,stderr:owned.stderr()}));
  });
  children.add(owned);
  // Start teardown as soon as the leader exits. An inherited pipe can keep
  // 'close' pending, and an idle group ID should not be kept until final cleanup.
  const reap=()=>{void stop(owned).catch(()=>{});};
  child.once('exit',reap);
  child.once('close',reap); // Includes failures to spawn.
  child.stdout.on('data',b=>out.push(b)); child.stderr.on('data',b=>err.push(b));
  return owned;
}

function stop(owned) {
  return owned.stopping??=(async()=>{
    // Signal the group even if the leader's stdio has already closed.
    await stopLinuxProcessGroup(owned.signal, delay);
    const result=await owned.closed;
    children.delete(owned);
    return result;
  })();
}

async function command(cmd,args,env,{cwd,timeout=15000}={}) {
  const owned=start(cmd,args,env,{cwd});
  let timer, expired=false;
  const timeoutResult=new Promise(resolve=>{
    timer=setTimeout(()=>{expired=true;resolve();},timeout);
  });
  try {
    // 'exit' can precede 'close' if a descendant inherited stdout/stderr.
    const exited=new Promise(resolve=>owned.child.once('exit',resolve));
    await Promise.race([timeoutResult,owned.closed,exited]);
    const result=await stop(owned);
    if(interrupted) throw interrupted;
    return {...result,stdout:owned.stdout().toString(),timedOut:expired};
  } finally { clearTimeout(timer); }
}

function requireSuccess(label,result) {
  if(result.code!==0 || result.timedOut) {
    throw Error(label+' failed ('+(result.timedOut?'timeout':result.signal||result.code)+'):\n'+result.stdout+result.stderr);
  }
  return result.stdout;
}

async function waitFor(label,owned,predicate,timeout=10000) {
  const deadline=Date.now()+timeout;
  while(Date.now()<deadline) {
    if(interrupted) throw interrupted;
    if(owned.child.exitCode!==null||owned.child.signalCode!==null||!owned.child.pid) {
      await owned.closed;
      throw Error(label+' exited: '+owned.log());
    }
    const result=await predicate();
    if(result) return result;
    await delay(100);
  }
  throw Error(label+' readiness timeout: '+owned.log());
}

async function isolatedEnvironment(tmp) {
  const env={PATH:'/usr/local/bin:/usr/bin:/bin',LANG:'C.UTF-8'};
  for(const [key,dir] of Object.entries({
    HOME:'home',XDG_CACHE_HOME:'cache',XDG_CONFIG_HOME:'config',XDG_DATA_HOME:'data',
    XDG_STATE_HOME:'state',XDG_RUNTIME_DIR:'runtime',SPOOL_HOME:'spool-home',
    CODEX_HOME:'codex',CLAUDE_CONFIG_DIR:'claude',
  })) {
    env[key]=path.join(run,dir);
    await fs.mkdir(env[key],{mode:0o700});
  }
  for(const key of ['TMPDIR','TMP','TEMP']) env[key]=tmp;
  return env;
}

async function openDisplay(env) {
  const authority=path.join(run,'Xauthority');
  const cookie=crypto.randomBytes(16).toString('hex');
  await fs.writeFile(authority,'',{mode:0o600});
  Object.assign(env,{XAUTHORITY:authority,XDG_SESSION_TYPE:'x11',WAYLAND_DISPLAY:''});
  const auth=async display=>requireSuccess('xauth',await command('xauth',['-f',authority,'add',display,'.',cookie],env));
  await auth(':0');
  const displayConfig=path.join(run,'xorg.conf');
  const size=config.largeDisplay?'1440x1000':'800x600';
  const [width,height]=size.split('x');
  const timing=config.largeDisplay?'120.70 1440 1528 1680 1920 1000 1003 1009 1048 -hsync +vsync':'40 800 840 968 1056 600 601 605 628';
  await fs.writeFile(displayConfig,
    'Section "ServerFlags"\n Option "AutoAddDevices" "false"\n Option "DontVTSwitch" "true"\nEndSection\n'+
    'Section "Device"\n Identifier "dummy"\n Driver "dummy"\n VideoRam 16384\nEndSection\n'+
    'Section "Monitor"\n Identifier "monitor"\n HorizSync 5-100\n VertRefresh 5-200\n Modeline "'+size+'" '+timing+'\nEndSection\n'+
    'Section "Screen"\n Identifier "screen"\n Device "dummy"\n Monitor "monitor"\n DefaultDepth 24\n SubSection "Display"\n Depth 24\n Virtual '+width+' '+height+'\n Modes "'+size+'"\n EndSubSection\nEndSection\n');
  const xorg=start('/usr/lib/xorg/Xorg',['-displayfd','3','-config',displayConfig,'-auth',authority,'-noreset','-nolisten','tcp','-logfile',path.join(run,'Xorg.log')],env,{extraStdio:['pipe']});
  let display=''; xorg.child.stdio[3].on('data',b=>{display+=b;});
  await waitFor('Xorg',xorg,()=>display.includes('\n'));
  if(!/^\d+$/.test(display.trim())) throw Error('Invalid display number');
  env.DISPLAY=report.display=':'+display.trim();
  report.server='Xorg dummy (isolated, authenticated, TCP disabled)';
  await auth(env.DISPLAY);
  if(config.largeDisplay) {
    const dimensions=requireSuccess('xdpyinfo',await command('xdpyinfo',[],env));
    const actual=dimensions.match(/dimensions:\s+(\d+x\d+) pixels/)?.[1];
    if(actual!==size) {
      const log=await fs.readFile(path.join(run,'Xorg.log'),'utf8');
      throw Error('Xorg selected '+actual+' instead of '+size+':\n'+log.split('\n').filter(line=>line.includes(size)).join('\n'));
    }
    report.displaySize=size;
  }
  if(config.windowManager) {
    const wm=start('dbus-run-session',['--','xfwm4','--sm-client-disable','--compositor=off','--vblank=off'],env);
    await waitFor('xfwm4',wm,async()=>{
      const result=await command('xprop',['-root','_NET_SUPPORTING_WM_CHECK'],env,{timeout:2000});
      return result.code===0 && /window id # 0x[1-9a-f][a-f0-9]*/i.test(result.stdout);
    });
    report.windowManager='xfwm4 (isolated)';
  }
}

async function collectArtifacts() {
  report.files=[];
  for(const {name,maxBytes} of config.files||[]) {
    const file=path.join(run,name);
    try {
      const stat=await fs.lstat(file);
      if(!stat.isFile()||stat.size===0||stat.size>maxBytes) throw Error('expected a nonempty file of at most '+maxBytes+' bytes');
      payloads[name]=(await fs.readFile(file)).toString('base64');
      report.files.push(name);
    } catch(error) {
      (report.artifactErrors??={})[name]=error.message;
      process.exitCode=1;
    }
  }
}

(async()=>{
  if(process.platform!=='linux'||process.arch!=='x64') throw Error('Expected Linux x64 box');
  const user=os.userInfo();
  const parent=path.join(os.tmpdir(),'spool-'+user.username.replace(/[^a-zA-Z0-9_-]/g,'_'),'spool');
  await fs.mkdir(parent,{recursive:true,mode:0o700});
  for(const dir of [path.dirname(parent),parent]) {
    const stat=await fs.lstat(dir);
    if(!stat.isDirectory()||stat.uid!==user.uid||(stat.mode&0o077)!==0) throw Error('Unsafe scratch parent: '+dir);
  }
  run=await fs.mkdtemp(path.join(parent,config.task+'.'));
  const tmp=path.join(run,'tmp'); await fs.mkdir(tmp,{mode:0o700});
  const chunks=[]; for await(const chunk of process.stdin) chunks.push(chunk);
  if(interrupted) throw interrupted;
  const data=Buffer.concat(chunks);
  const sha256=crypto.createHash('sha256').update(data).digest('hex');
  if(sha256!==process.argv[1]) throw Error('Transferred binary checksum mismatch');
  const binary=config.binaryName&&path.join(run,config.binaryName);
  if(binary) {
    report.sha256=sha256;
    await fs.writeFile(binary,data,{mode:0o700});
  }
  if(config.fixture!==undefined) await fs.writeFile(path.join(run,'fixture.js'),config.fixture,{mode:0o600});
  const env=config.isolated?await isolatedEnvironment(tmp):{...process.env,TMPDIR:tmp,TMP:tmp,TEMP:tmp};
  env.SPOOL_RUN_ROOT=run;
  await openDisplay(env);
  Object.assign(env,Object.fromEntries(Object.entries(config.env).map(([key,value])=>[key,value.replaceAll('@RUN@',run)])));
  if(prepare) await prepare({fs,constants,writeSync,path,crypto,run,env,report,start,stop,command,requireSuccess,waitFor,delay,cleanup:fn=>cleanups.push(fn)});
  if(binary) {
    const args=config.args.map(value=>value.replaceAll('@RUN@',run));
    const result=await command('dbus-run-session',['--',binary,...args],env,{timeout:config.timeout});
    report.exitCode=result.code; report.log=result.stdout+result.stderr;
    if(result.signal) report.signal=result.signal;
    if(result.timedOut) report.error='Linux application exceeded '+config.timeout+'ms';
    if(config.goTest) {
      report.passed=(result.stdout.match(/^--- PASS:/gm)||[]).length;
      report.skipped=(result.stdout.match(/^--- SKIP:/gm)||[]).length;
    }
    if(result.code!==0||result.timedOut) process.exitCode=1;
    await collectArtifacts();
  } else {
    report.exitCode=0;
  }
})().catch(async error=>{
  report.error=error.stack;process.exitCode=1;
  if(run) try{report.xorgLog=await fs.readFile(path.join(run,'Xorg.log'),'utf8');}catch{}
}).finally(async()=>{
  const errors=await runBoxCleanups(cleanups);
  if(errors.length){report.cleanupErrors=errors;process.exitCode=1;}
  try {
    const stopped=await Promise.allSettled([...children].map(stop));
    const failures=stopped.filter(result=>result.status==='rejected').map(result=>result.reason);
    if(failures.length) throw Error(failures.map(String).join('; ')+'; scratch retained at '+run);
    if(run){await fs.rm(run,{recursive:true,force:true});report.cleaned=true;}
  } catch(error) {
    report.cleanupError=error.stack;process.exitCode=1;
  }
  console.log('SPOOL_BOX_REPORT '+JSON.stringify({report,payloads}));
});
`;

async function runBox({ box, data = Buffer.alloc(0), prepare, ...config }) {
  const program = `const prepare = ${prepare ? `(${prepare.toString()})` : "null"};\n${remoteRunner}`;
  const hash = createHash("sha256").update(data).digest("hex");
  const result = await command(
    "bunx",
    [
      "--yes",
      "@simular-ai/box",
      "exec",
      "--box",
      box,
      "--",
      "node",
      "-e",
      program,
      hash,
      JSON.stringify(config),
    ],
    { input: data },
  );
  const prefix = "SPOOL_BOX_REPORT ";
  const line = result.stdout
    .trim()
    .split("\n")
    .findLast((value) => value.startsWith(prefix));
  let report, payloads;
  try {
    ({ report, payloads } = JSON.parse(line?.slice(prefix.length)));
  } catch {
    report = {
      error:
        result.stderr ||
        result.stdout ||
        `Box exited ${result.code} without a report`,
    };
  }
  report.boxExitCode = result.code;
  if (result.code !== 0 || report.exitCode !== 0 || !report.cleaned || report.cleanupErrors?.length || report.cleanupError)
    process.exitCode = 1;
  return { ...result, report, payloads };
}

export async function runLinuxBoxGoTest({
  task,
  packagePath,
  box = "main",
  env = {},
  fixture,
}) {
  const run = runRoot(task);
  const binaryName = "native.test";
  const data = await crossBuild(
    run,
    binaryName,
    ["test", "-c", "-ldflags=-s -w"],
    packagePath,
  );
  let fixtureSource;
  if (fixture) {
    const output = path.join(run, "fixture.js");
    const bundle = await command("bun", [
      "build",
      fixture,
      "--target",
      "browser",
      "--outfile",
      output,
    ]);
    if (bundle.code !== 0) throw new Error(bundle.stderr || bundle.stdout);
    fixtureSource = await readFile(output, "utf8");
  }
  const { code, stdout, stderr, report } = await runBox({
    task,
    box,
    data,
    binaryName,
    env,
    fixture: fixtureSource,
    goTest: true,
    args: ["-test.v", "-test.timeout=45s"],
    timeout: 60000,
  });
  const artifacts = path.resolve("build/artifacts", task);
  await mkdir(artifacts, { recursive: true });
  await writeFile(path.join(artifacts, "native.log"), stdout + stderr);
  await writeFile(
    path.join(artifacts, "report.json"),
    JSON.stringify(report, null, 2) + "\n",
  );
  console.log(report.log || report.error || report);
  if (report.xorgLog) console.log(report.xorgLog);
  console.log(
    JSON.stringify({
      exitCode: code,
      passed: report.passed,
      skipped: report.skipped,
      cleaned: report.cleaned,
      report: path.join(artifacts, "report.json"),
    }),
  );
  return report;
}

async function removeArtifact(file) {
  try { await unlink(file); }
  catch (error) { if (error.code !== "ENOENT") throw error; }
}

// Serialize publishers for the same task, and only replace files managed by
// this runner. Artifacts from older versions at the parent path are untouched.
export async function publishLinuxBoxDesktop(artifactDir, files, run) {
  const names = new Set();
  for (const { name } of files) {
    if (!/^[a-z][a-z0-9_.-]*$/.test(name) || name === "runner.json" || names.has(name))
      throw new Error(`Invalid or duplicate artifact name: ${name}`);
    names.add(name);
  }
  await mkdir(artifactDir, { recursive: true });
  const lock = path.join(artifactDir, ".publish.lock");
  try { await mkdir(lock); }
  catch (error) {
    if (error.code === "EEXIST") throw new Error(`Another check owns ${lock}`);
    throw error;
  }
  const temporary = path.join(lock, "runner.json");
  const manifest = path.join(artifactDir, "runner.json");
  async function writeReport(report, phase, published) {
    const missingFiles = files.map(({ name }) => name).filter((name) => !published.includes(name));
    await writeFile(temporary, JSON.stringify({ ...report, phase, files: published, missingFiles }, null, 2) + "\n", { flag: "wx" });
    await rename(temporary, manifest);
  }
  const published = [];
  try {
    await writeReport({}, "running", published);
    try {
      for (const { name } of files) await removeArtifact(path.join(artifactDir, name));
      const result = await run();
      for (const { name } of files) {
        if (typeof result.payloads?.[name] !== "string" || !result.payloads[name]) continue;
        const staged = path.join(lock, name);
        try {
          await writeFile(staged, Buffer.from(result.payloads[name], "base64"), { flag: "wx" });
          await rename(staged, path.join(artifactDir, name));
          published.push(name);
        } finally {
          await removeArtifact(staged);
        }
      }
      await writeReport(result.report, "finished", published);
      return result;
    } catch (error) {
      await removeArtifact(temporary);
      await writeReport({ error: error?.message || String(error) }, "finished", published);
      throw error;
    }
  } finally {
    try { await removeArtifact(temporary); }
    finally { await rmdir(lock); }
  }
}

export async function runLinuxBoxDesktop({
  task,
  box = "main",
  args,
  files,
  prepare,
  fixtureOnly = false,
}) {
  const run = runRoot(task);
  let interrupted;
  const interrupts = new Map(["SIGINT", "SIGTERM"].map((signal) => [signal, () => { interrupted ??= signal; }]));
  function checkInterrupted() {
    if (interrupted) throw new Error(`Interrupted by ${interrupted}`);
  }
  async function check() {
    checkInterrupted();
    const binaryName = fixtureOnly ? undefined : "spool-desktop";
    const data = fixtureOnly
      ? undefined
      : await crossBuild(
          run,
          binaryName,
          ["build", "-ldflags=-s -w -X github.com/egoist/mygo.production=1"],
          "./cmd/desktop",
        );
    checkInterrupted();
    const result = await runBox({
      task,
      box,
      data,
      binaryName,
      args,
      files,
      prepare,
      env: {},
      isolated: true,
      largeDisplay: true,
      windowManager: true,
      timeout: 150000,
    });
    checkInterrupted();
    if (result.stderr) result.report.boxStderr = result.stderr;
    return result;
  }
  const artifactDir = fixtureOnly ? undefined : path.resolve("build/artifacts", task, "current");
  for (const [signal, onSignal] of interrupts) process.on(signal, onSignal);
  let code, report;
  try {
    ({ code, report } = artifactDir
      ? await publishLinuxBoxDesktop(artifactDir, files, check)
      : await check());
  } finally {
    for (const [signal, onSignal] of interrupts) process.removeListener(signal, onSignal);
  }
  if (report.error) console.error(report.error);
  if (report.log) console.log(report.log);
  console.log(
    JSON.stringify({
      exitCode: code,
      ...report,
      log: undefined,
      xorgLog: undefined,
      artifactDir,
    }),
  );
  return report;
}
