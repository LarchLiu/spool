// Run the current Linux capture package on an owned virtual display in box.
// Invoke through tools/run.sh; requires an already authenticated box CLI.
import { runLinuxBoxGoTest } from "./linux-box-test.mjs";

await runLinuxBoxGoTest({
  task: "screenshot-linux-box",
  packagePath: "./internal/screencapture",
  box: process.argv[2] || "main",
  env: { SPOOL_SCREENSHOT_XVFB: "1", SPOOL_SCREENSHOT_PORTAL_FIXTURE: "1" },
});
