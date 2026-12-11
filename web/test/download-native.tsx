// 仅供显式启用的 macOS 原生下载验证；使用生产控件、桥接和流式下载代码。
import { useState } from "react";
import { createRoot } from "react-dom/client";
import { FileDownloadStatus, useFileDownload } from "../src/use-file-download";
import { translator } from "../src/i18n";
import "../src/style.css";

function DownloadNativeFixture() {
  const download = useFileDownload();
  const [unknown, setUnknown] = useState(false);
  const t = translator("zh-CN");
  return (
    <main style={{ margin: "60px auto", maxWidth: 640, padding: 24 }}>
      <h1>原生文件下载验证</h1>
      <p>本机合成文件 · 独立临时保存目录 · 真实 WKWebView</p>
      <label>
        <input id="unknown" type="checkbox" checked={unknown}
          disabled={download.downloading} onChange={event => setUnknown(event.target.checked)} />
        未知文件总量
      </label>
      <p>
        <button id="download" disabled={download.downloading}
          onClick={() => download.download(`/api/chats/synthetic/file?download=1${unknown ? "&unknown=1" : ""}`, "report.bin", t)}>
          下载 report.bin
        </button>
      </p>
      <FileDownloadStatus notice={download.notice} dismiss={download.dismiss} cancel={download.cancel} t={t} />
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<DownloadNativeFixture />);
