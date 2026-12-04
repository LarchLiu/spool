// sh tools/run.sh meeting-linux-box bun tools/meeting-linux-box.mjs [--fixture-only]
import { runLinuxBoxDesktop } from './linux-box-test.mjs';

// This function runs inside the Box process supervisor. Do not close over local
// variables: the Box receives only the runner and, for the UI smoke, the binary.
async function prepareMeetingAudio({fs, constants, writeSync, path, crypto, run, env, report, start, stop, command, requireSuccess, waitFor, cleanup}) {
  const downloads = path.join(run, 'downloads');
  const extracted = path.join(run, 'extracted');
  const pulse = path.join(env.XDG_RUNTIME_DIR, 'pulse');
  for (const dir of [downloads, extracted, pulse]) await fs.mkdir(dir, {mode: 0o700});
  // The Ubuntu Noble Box already provides libpulse0 and the rest of the shared
  // runtime. Use its authenticated APT indexes; download into our own directory
  // and extract without dpkg installation, maintainer scripts, or sudo.
  const packages = ['pulseaudio', 'pulseaudio-utils', 'libfftw3-single3', 'libsnapd-glib-2-1', 'libsoxr0', 'libspeexdsp1', 'libtdb1'];
  requireSuccess('PulseAudio package download', await command('apt-get', [
    '-o', 'APT::Get::AllowUnauthenticated=false', '-o', 'Acquire::Retries=2',
    '-o', 'Acquire::http::Timeout=12', '-o', 'Acquire::https::Timeout=12', 'download', ...packages,
  ], env, {cwd: downloads, timeout: 60000}));
  const archives = (await fs.readdir(downloads)).filter(name => name.endsWith('.deb'));
  for (const pkg of packages) {
    const matches = archives.filter(name => name.startsWith(pkg + '_') && name.endsWith('_amd64.deb'));
    if (matches.length !== 1) throw Error('Expected one Ubuntu amd64 archive for ' + pkg);
    const archive = path.join(downloads, matches[0]);
    if (!(await fs.lstat(archive)).isFile()) throw Error('Not a regular package archive: ' + matches[0]);
    const destination = path.join(extracted, pkg);
    await fs.mkdir(destination, {mode: 0o700});
    requireSuccess('Extract ' + pkg, await command('dpkg-deb', ['--extract', archive, destination], env));
  }
  const libraries = packages.slice(2).map(pkg => path.join(extracted, pkg, 'usr/lib/x86_64-linux-gnu'));
  const daemonRoot = path.join(extracted, 'pulseaudio');
  async function packagedFile(name) {
    const listing = requireSuccess('Find ' + name, await command('find', [daemonRoot, '-type', 'f', '-name', name], env)).trim();
    if (!listing || listing.includes('\n')) throw Error('Expected one packaged ' + name);
    return listing;
  }
  const modules = path.dirname(await packagedFile('module-pipe-source.so'));
  const coreLibraries = path.dirname(await packagedFile('libpulsecore-*.so'));
  const daemon = path.join(daemonRoot, 'usr/bin/pulseaudio');
  const utils = path.join(extracted, 'pulseaudio-utils/usr/bin');
  const pactl = path.join(utils, 'pactl');
  const socket = path.join(pulse, 'native');
  const fifo = path.join(pulse, 'microphone.pcm');
  const cookie = path.join(pulse, 'cookie');
  const clientConfig = path.join(run, 'pulse-client.conf');
  const serverConfig = path.join(run, 'pulse-server.pa');
  await fs.writeFile(cookie, crypto.randomBytes(256), {mode: 0o600});
  await fs.writeFile(clientConfig, 'autospawn = no\nenable-shm = no\n');
  const source = 'spool_meeting_mic';
  await fs.writeFile(serverConfig, [
    '.fail',
    'load-module module-native-protocol-unix socket=' + socket + ' auth-cookie=' + cookie,
    'load-module module-pipe-source source_name=' + source + ' file=' + fifo + ' format=s16le rate=16000 channels=1',
    'set-default-source ' + source,
    '',
  ].join('\n'));
  Object.assign(env, {PULSE_SERVER: 'unix:' + socket, PULSE_COOKIE: cookie, PULSE_CLIENTCONFIG: clientConfig, PULSE_RUNTIME_PATH: pulse, PULSE_STATE_PATH: pulse});
  const audioEnv = {
    ...env, LD_LIBRARY_PATH: [...libraries, coreLibraries, modules].join(':'),
    DBUS_SESSION_BUS_ADDRESS: 'unix:path=' + path.join(pulse, 'no-session-bus'),
    DBUS_SYSTEM_BUS_ADDRESS: 'unix:path=' + path.join(pulse, 'no-system-bus'),
  };
  const pa = start(daemon, [
    '-n', '-F', serverConfig, '--dl-search-path=' + modules, '--daemonize=no',
    '--use-pid-file=no', '--log-target=stderr', '--exit-idle-time=-1',
    '--disable-shm=yes', '--high-priority=no', '--realtime=no',
  ], audioEnv);
  cleanup(() => { report.pulseLog = pa.log(); });
  const status = args => command(pactl, args, audioEnv, {timeout: 2000});
  await waitFor('PulseAudio', pa, async () => {
    const [sock, pipe] = await Promise.all([fs.lstat(socket).catch(() => null), fs.lstat(fifo).catch(() => null)]);
    return sock?.isSocket() && pipe?.isFIFO() && (await status(['get-default-source'])).stdout.trim() === source;
  });
  const sources = JSON.parse(requireSuccess('PulseAudio sources', await status(['--format=json', 'list', 'sources'])));
  if (sources.length !== 1 || sources[0].name !== source || sources[0].monitor_of_sink != null || !/^s16le 1ch 16000Hz$/.test(sources[0].sample_specification)) {
    throw Error('Expected only the private non-monitor 16 kHz FIFO source: ' + JSON.stringify(sources));
  }

  // Five 20 ms blocks contain exactly 44 cycles: repeatedly writing them at
  // 16 kHz preserves phase at every boundary. Nonblocking writes cannot stall
  // the supervisor if the source isn't being read yet.
  const samplesPerBlock = 320;
  const blocks = Array.from({length: 5}, (_, block) => {
    const pcm = Buffer.alloc(samplesPerBlock * 2);
    for (let i = 0; i < samplesPerBlock; i++) {
      const value = Math.round(12000 * Math.sin(2 * Math.PI * 440 * (block * samplesPerBlock + i) / 16000));
      pcm.writeInt16LE(value, i * 2);
    }
    return pcm;
  });
  const writer = await fs.open(fifo, constants.O_WRONLY | constants.O_NONBLOCK | constants.O_NOFOLLOW);
  let blockIndex = 0, writeError;
  const feed = setInterval(() => {
    try {
      const block = blocks[blockIndex];
      if (writeSync(writer.fd, block) !== block.length) throw Error('Short write to PulseAudio FIFO');
      blockIndex = (blockIndex + 1) % blocks.length;
    } catch (error) {
      if (error.code === 'EAGAIN') return;
      writeError = error;
      clearInterval(feed);
    }
  }, 20);
  cleanup(async () => {
    clearInterval(feed);
    await writer.close();
    if (writeError) throw writeError;
  });

  // Verify the daemon and PCM before starting any Go app. No capture is saved
  // or copied: only the measured sample count/peak/frequency enter runner.json.
  const recorder = start(path.join(utils, 'parec'), [
    '--raw', '--device=@DEFAULT_SOURCE@', '--format=s16le', '--rate=16000', '--channels=1', '--latency-msec=50',
  ], audioEnv);
  try {
    await waitFor('PulseAudio PCM validation', recorder, () => recorder.stdout().length >= 32000, 5000);
    const pcm = recorder.stdout().subarray(0, 32000);
    let peak = 0, crossings = 0, previous = 0;
    for (let offset = 0; offset < pcm.length; offset += 2) {
      const sample = pcm.readInt16LE(offset);
      peak = Math.max(peak, Math.abs(sample));
      if (sample > 0 && previous <= 0) crossings++;
      previous = sample;
    }
    if (peak !== 12000 || Math.abs(crossings - 440) > 5) throw Error('Unexpected source PCM: peak ' + peak + ', frequency ' + crossings + ' Hz');
    report.audio = {source, rate: 16000, channels: 1, format: 's16le', verifiedSamples: pcm.length / 2, peak, frequencyHz: crossings};
  } finally {
    await stop(recorder);
  }
}

const options = process.argv.slice(2);
if (options.length > 1 || (options.length && options[0] !== '--fixture-only')) {
  throw Error('Usage: sh tools/run.sh meeting-linux-box bun tools/meeting-linux-box.mjs [--fixture-only]');
}
await runLinuxBoxDesktop({
  task: 'meeting-linux-box',
  args: ['--release-smoke', '@RUN@/report.json', '--smoke-probe', 'meetings'],
  files: [
    {name: 'report.json', maxBytes: 256 * 1024},
    {name: 'report.json-meeting.png', maxBytes: 4 * 1024 * 1024},
    {name: 'report.json-recording.png', maxBytes: 4 * 1024 * 1024},
  ],
  prepare: prepareMeetingAudio,
  fixtureOnly: options[0] === '--fixture-only',
});
