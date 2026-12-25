import Foundation
import PDFKit

// 仅用于本地浏览器导出验收；逐页提取实际 PDF 文本，不依赖屏幕 DOM。
guard CommandLine.arguments.count == 3,
      let document = PDFDocument(url: URL(fileURLWithPath: CommandLine.arguments[1])) else {
    fputs("usage: inspect-pdf.swift input.pdf output.txt\n", stderr)
    exit(1)
}
var pages: [String] = []
for index in 0..<document.pageCount {
    pages.append(document.page(at: index)?.string ?? "")
}
do {
    try pages.joined(separator: "\n\u{000c}\n").write(
        toFile: CommandLine.arguments[2], atomically: true, encoding: .utf8
    )
    print("PDF pages: \(document.pageCount)")
    // 保留首尾页图供目视核验，避免将DOM打印预览当作实际PDF结果。
    let output = URL(fileURLWithPath: CommandLine.arguments[2]).deletingPathExtension()
    for index in Set([0, document.pageCount - 1]).sorted() where index >= 0 {
        guard let page = document.page(at: index) else { continue }
        let image = page.thumbnail(of: NSSize(width: 900, height: 1200), for: .mediaBox)
        guard let tiff = image.tiffRepresentation,
              let bitmap = NSBitmapImageRep(data: tiff),
              let png = bitmap.representation(using: .png, properties: [:]) else { continue }
        try png.write(to: URL(fileURLWithPath: output.path + "-page-\(index + 1).png"))
    }
} catch {
    fputs("\(error)\n", stderr)
    exit(1)
}
