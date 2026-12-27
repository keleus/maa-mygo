// The Finder window uses this artwork at 1x and 2x. App and folder icons are live.
import AppKit

let directory = URL(fileURLWithPath: CommandLine.arguments[1])
let width = 640, height = 388
for scale in [1, 2] {
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width * scale,
        pixelsHigh: height * scale, bitsPerSample: 8, samplesPerPixel: 4,
        hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0,
        bitsPerPixel: 0)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
    let context = NSGraphicsContext.current!.cgContext
    context.scaleBy(x: CGFloat(scale), y: CGFloat(scale))
    let accent = NSColor(srgbRed: 0.03, green: 0.49, blue: 0.43, alpha: 1)
    let ink = NSColor(srgbRed: 0.09, green: 0.16, blue: 0.2, alpha: 1)
    let gray = NSColor(srgbRed: 0.31, green: 0.39, blue: 0.43, alpha: 1)
    NSGradient(starting: NSColor(srgbRed: 0.87, green: 0.95, blue: 0.93, alpha: 1),
        ending: NSColor(srgbRed: 0.97, green: 0.98, blue: 0.99, alpha: 1))!
        .draw(in: NSRect(x: 0, y: 0, width: width, height: height), angle: -76)
    func label(_ text: String, _ y: CGFloat, _ size: CGFloat, _ weight: NSFont.Weight, _ color: NSColor) {
        let attr: [NSAttributedString.Key: Any] = [
            .font: NSFont.systemFont(ofSize: size, weight: weight), .foregroundColor: color
        ]
        let str = text as NSString
        let box = str.size(withAttributes: attr)
        str.draw(at: NSPoint(x: (CGFloat(width) - box.width) / 2,
                            y: CGFloat(height) - y - box.height / 2), withAttributes: attr)
    }
    label("安装 MaaMac", 55, 26, .semibold, ink)
    label("把左侧的应用拖进右侧的「应用程序」文件夹", 92, 15, .regular, gray)
    for x in [172,468] {
        let rect = NSRect(x: x - 85, y: 92, width: 170, height: 164)
        let box = NSBezierPath(roundedRect: rect, xRadius: 24, yRadius: 24)
        NSColor.white.withAlphaComponent(0.74).setFill()
        box.fill()
        box.lineWidth = 1
        NSColor.white.setStroke()
        box.stroke()
    }
    let arrow = NSBezierPath()
    arrow.lineWidth = 4
    arrow.lineJoinStyle = .round
    arrow.lineCapStyle = .round
    arrow.move(to: NSPoint(x: 292, y: 188))
    arrow.line(to: NSPoint(x: 348, y: 188))
    arrow.move(to: NSPoint(x: 334, y: 202))
    arrow.line(to: NSPoint(x: 348, y: 188))
    arrow.line(to: NSPoint(x: 334, y: 174))
    accent.setStroke()
    arrow.stroke()
    label("安装后打开 MaaMac，按向导设置核心、设备和权限", 342, 13.5, .medium, accent)
    NSGraphicsContext.restoreGraphicsState()
    let suffix = scale == 2 ? "@2x" : ""
    try bitmap.representation(using: .png, properties: [:])!.write(
        to: directory.appendingPathComponent("install\(suffix).png"))
}
