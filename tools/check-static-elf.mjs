import { openSync, readSync, closeSync } from "node:fs";

// Read just the ELF64 header and program headers, so cross-build hosts can
// check the actual Linux release binary without target readelf or execution.
export function checkStaticELF(path) {
  const file = openSync(path, "r");
  try {
    const read = (length, offset) => {
      const data = Buffer.alloc(length);
      if (readSync(file, data, 0, length, offset) !== length) throw new Error(`Incomplete ELF header: ${path}`);
      return data;
    };
    const header = read(64, 0);
    if (header.readUInt32BE(0) !== 0x7f454c46 || header[4] !== 2 || header[5] !== 1) throw new Error(`Not a Linux ELF64 LE executable: ${path}`);
    const offset = Number(header.readBigUInt64LE(32));
    const size = header.readUInt16LE(54);
    const count = header.readUInt16LE(56);
    if (offset < header.length || size < 56 || count === 0) throw new Error(`Missing ELF program headers: ${path}`);
    const entries = read(size * count, offset);
    for (let i = 0; i < count; i++) {
      const type = entries.readUInt32LE(i * size);
      if (type === 2 || type === 3) throw new Error(`Linux server must be static (PT_DYNAMIC/PT_INTERP present): ${path}`);
    }
  } finally {
    closeSync(file);
  }
}
