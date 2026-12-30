// Run `swift scripts/tray-icons.swift` from the repository root to regenerate
// the 18 pt AppKit template images. Keep the mark aligned with icon.swift.
import AppKit

func render(_ name: String, frame: Int? = nil) throws {
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 36, pixelsHigh: 36,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
    let gc = NSGraphicsContext.current!.cgContext
    gc.scaleBy(x: 2, y: 2)
    gc.clear(CGRect(x: 0, y: 0, width: 18, height: 18))
    gc.setStrokeColor(NSColor.black.cgColor)
    gc.setFillColor(NSColor.black.cgColor)
    gc.setLineCap(.round)
    gc.setLineJoin(.round)
    gc.setLineWidth(2.25)
    gc.addLines(between: [CGPoint(x: 2.25, y: 4.5), CGPoint(x: 2.25, y: 15),
                          CGPoint(x: 8.75, y: 8.5), CGPoint(x: 15.25, y: 15)])
    gc.strokePath()
    if let frame {
        // Keep the M fixed. Rotate a round-ended arc in the space below it.
        let start = CGFloat.pi / 2 - CGFloat(frame) * .pi / 4
        gc.setLineWidth(1.75)
        gc.addArc(center: CGPoint(x: 13, y: 4.5), radius: 3,
                  startAngle: start, endAngle: start - .pi * 1.35, clockwise: true)
        gc.strokePath()
    } else if name == "tray-busy" {
        gc.setLineWidth(1.5)
        gc.addLines(between: [CGPoint(x: 11.5, y: 2.5), CGPoint(x: 11.5, y: 7),
                              CGPoint(x: 16, y: 4.75)])
        gc.closePath()
        gc.drawPath(using: .fillStroke)
    } else {
        gc.addLines(between: [CGPoint(x: 9.25, y: 5), CGPoint(x: 11.5, y: 2.75),
                              CGPoint(x: 16, y: 7.25)])
        gc.strokePath()
    }
    NSGraphicsContext.restoreGraphicsState()
    let file = URL(fileURLWithPath: "assets/mygo/\(name).png")
    try bitmap.representation(using: .png, properties: [:])!.write(to: file)
}

try render("tray-idle")
try render("tray-busy")
for i in 0..<8 {
    try render("tray-running-\(i)", frame: i)
}
