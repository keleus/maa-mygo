// Native macOS icon source. The two strokes mark an M and a check.
import AppKit
let out = URL(fileURLWithPath: CommandLine.arguments[1])
for size in [16, 32, 128, 256, 512] {
    for factor in [1,2] {
        let pixels = size * factor
        let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels,
            bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
            colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
        let gc = NSGraphicsContext.current!.cgContext
        gc.scaleBy(x: CGFloat(pixels)/1024, y: CGFloat(pixels)/1024)
        let body = NSBezierPath(roundedRect: NSRect(x: 88,y: 88,width:848,height:848), xRadius:198,yRadius:198)
        gc.saveGState()
        gc.setShadow(offset:CGSize(width:0,height:-14),blur:32,color:NSColor.black.withAlphaComponent(0.32).cgColor)
        NSColor.black.setFill();body.fill()
        gc.restoreGState()
        let top=NSColor(srgbRed:0.07,green:0.68,blue:0.58,alpha:1)
        let base=NSColor(srgbRed:0.01,green:0.27,blue:0.29,alpha:1)
        NSGradient(starting:top,ending:base)!.draw(in:body,angle:-72)
        NSColor.white.withAlphaComponent(0.20).setStroke();body.lineWidth=6;body.stroke()
        func stroke(_ vertices: [(CGFloat,CGFloat)],_ color:NSColor){
            let path=NSBezierPath()
            path.lineWidth=86;path.lineJoinStyle = .round;path.lineCapStyle = .round
            path.move(to:NSPoint(x:vertices[0].0,y:vertices[0].1))
            for (x,y) in vertices.dropFirst(){path.line(to:NSPoint(x:x,y:y))}
            color.setStroke();path.stroke()
        }
        stroke([(273,328),(273,688),(510,448),(748,688)],.white)
        stroke([(550,311),(621,240),(786,409)],NSColor(srgbRed:0.59,green:1,blue:0.82,alpha:1))
        NSGraphicsContext.restoreGraphicsState()
        let suffix = factor == 2 ? "@2x" : ""
        let url=out.appendingPathComponent("icon_\(size)x\(size)\(suffix).png")
        try bitmap.representation(using:.png,properties:[:])!.write(to:url)
    }
}
