import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";

const [sdkPath, source, actual, dir, upToMessageId] = process.argv.slice(2);
const sdk = await import(pathToFileURL(sdkPath).href);
const expected = await sdk.forkSession(source, { dir, ...(upToMessageId ? { upToMessageId } : {}) });
try {
  const content = async id => (await sdk.getSessionMessages(id, { dir })).map(message => ({
    type: message.type, message: message.message,
  }));
  assert.deepEqual(await content(actual), await content(expected.sessionId));
} finally {
  await sdk.deleteSession(expected.sessionId);
}
