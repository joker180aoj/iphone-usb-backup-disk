import AppKit
import Foundation

func col(_ r: Int, _ g: Int, _ b: Int, _ a: CGFloat = 1) -> NSColor {
    NSColor(srgbRed: CGFloat(r) / 255, green: CGFloat(g) / 255, blue: CGFloat(b) / 255, alpha: a)
}
func rounded(_ x: CGFloat, _ y: CGFloat, _ w: CGFloat, _ h: CGFloat, _ r: CGFloat) -> NSBezierPath {
    NSBezierPath(roundedRect: NSRect(x: x, y: y, width: w, height: h), xRadius: r, yRadius: r)
}
func fill(_ p: NSBezierPath, _ c: NSColor) {
    c.setFill()
    p.fill()
}
func gradient(_ p: NSBezierPath, _ a: NSColor, _ b: NSColor, _ angle: CGFloat) {
    NSGradient(starting: a, ending: b)!.draw(in: p, angle: angle)
}
func draw() {
    let shadow = NSShadow()
    shadow.shadowBlurRadius = 24
    shadow.shadowOffset = NSSize(width: 0, height: -14)
    shadow.shadowColor = col(6, 26, 57, 0.25)
    NSGraphicsContext.saveGraphicsState()
    shadow.set()
    let tile = rounded(99, 100, 826, 826, 193)
    fill(tile, col(4, 35, 75))
    NSGraphicsContext.restoreGraphicsState()
    gradient(tile, col(11, 43, 85), col(28, 121, 188), 55)
    let phone = rounded(320, 244, 384, 586, 81)
    NSGraphicsContext.saveGraphicsState()
    shadow.set()
    fill(phone, col(255, 255, 255))
    NSGraphicsContext.restoreGraphicsState()
    gradient(phone, col(158, 209, 251), col(251, 254, 255), 75)
    let face = rounded(348, 269, 328, 535, 56)
    gradient(face, col(10, 91, 193), col(44, 208, 205), 60)
    fill(rounded(442, 755, 140, 23, 12), col(11, 53, 93))
    let arrow = NSBezierPath()
    arrow.move(to: NSPoint(x: 512, y: 676))
    arrow.line(to: NSPoint(x: 512, y: 504))
    arrow.move(to: NSPoint(x: 432, y: 582))
    arrow.line(to: NSPoint(x: 512, y: 502))
    arrow.line(to: NSPoint(x: 592, y: 582))
    arrow.lineWidth = 38
    arrow.lineCapStyle = .round
    arrow.lineJoinStyle = .round
    NSColor.white.setStroke()
    arrow.stroke()
    let drive = rounded(212, 198, 600, 217, 70)
    NSGraphicsContext.saveGraphicsState()
    shadow.set()
    fill(drive, col(227, 240, 250))
    NSGraphicsContext.restoreGraphicsState()
    gradient(drive, col(162, 190, 219), col(244, 252, 255), 90)
    gradient(rounded(228, 209, 568, 146, 59), col(238, 245, 253), col(199, 218, 237), 90)
    fill(rounded(283, 267, 266, 27, 13), col(61, 83, 117))
    fill(rounded(679, 254, 53, 53, 26.5), col(36, 96, 106))
    fill(rounded(685, 260, 41, 41, 20.5), col(37, 226, 151))
}
let dir = URL(fileURLWithPath: CommandLine.arguments[1])
try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
for size in [16, 32, 128, 256, 512] {
    for scale in 1...2 {
        let dim = size * scale
        let rep = NSBitmapImageRep(
            bitmapDataPlanes: nil, pixelsWide: dim, pixelsHigh: dim, bitsPerSample: 8, samplesPerPixel: 4,
            hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
        let ratio = CGFloat(dim) / 1024
        NSGraphicsContext.current?.cgContext.scaleBy(x: ratio, y: ratio)
        draw()
        NSGraphicsContext.restoreGraphicsState()
        let name = "icon_\(size)x\(size)" + (scale == 2 ? "@2x" : "") + ".png"
        try rep.representation(using: .png, properties: [:])!.write(to: dir.appendingPathComponent(name))
    }
}
