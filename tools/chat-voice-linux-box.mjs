import { runLinuxBoxGoTest } from "./linux-box-test.mjs";

await runLinuxBoxGoTest({
  task: "chat-voice-linux-box",
  packagePath: "./internal/chatwebview",
  box: process.argv[2] || "main",
  fixture: "web/test/native-voice-fixture.ts",
  env: {
    SPOOL_CHAT_VOICE_NATIVE: "1",
    SPOOL_CHAT_VOICE_FIXTURE: "@RUN@/fixture.js",
  },
});
