// Draws the app icon as a 1024 px PNG: swift make_icon.swift out.png
import AppKit

let size = 1024.0
let image = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(size), pixelsHigh: Int(size),
                             bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                             colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: image)
let context = NSGraphicsContext.current!.cgContext

func color(_ hex: Int, _ alpha: Double = 1) -> NSColor {
    NSColor(deviceRed: Double(hex >> 16 & 255) / 255, green: Double(hex >> 8 & 255) / 255,
            blue: Double(hex & 255) / 255, alpha: alpha)
}
func circle(_ x: Double, _ y: Double, _ r: Double) -> NSBezierPath {
    NSBezierPath(ovalIn: NSRect(x: x - r, y: y - r, width: 2 * r, height: 2 * r))
}
func withShadow(_ alpha: Double, blur: Double, drop: Double, _ draw: () -> Void) {
    context.saveGState()
    context.setShadow(offset: CGSize(width: 0, height: -drop), blur: blur,
                      color: color(0x001A33, alpha).cgColor)
    context.beginTransparencyLayer(auxiliaryInfo: nil)
    draw()
    context.endTransparencyLayer()
    context.restoreGState()
}

// Background, with the margin macOS icons normally have.
let tile = NSBezierPath(roundedRect: NSRect(x: 100, y: 100, width: 824, height: 824),
                        xRadius: 186, yRadius: 186)
withShadow(0.35, blur: 24, drop: 10) { color(0x1E6FD9).setFill(); tile.fill() }
NSGradient(starting: color(0x4FB4F7), ending: color(0x1557C0))!.draw(in: tile, angle: -90)

// Cloud.
withShadow(0.28, blur: 36, drop: 16) {
    NSColor.white.setFill()
    circle(512, 560, 192).fill()
    circle(330, 478, 124).fill()
    circle(700, 484, 130).fill()
    NSRect(x: 330, y: 354, width: 370, height: 200).fill()
}

// Lens.
color(0x16283F).setFill(); circle(512, 540, 146).fill()
color(0x8FA6BF).setFill(); circle(512, 540, 126).fill()
NSGradient(starting: color(0x2F5D94), ending: color(0x0E1C30))!.draw(in: circle(512, 540, 115), angle: -60)

// Download arrow.
let arrow = NSBezierPath()
arrow.move(to: NSPoint(x: 512, y: 604)); arrow.line(to: NSPoint(x: 512, y: 480))
arrow.move(to: NSPoint(x: 460, y: 530)); arrow.line(to: NSPoint(x: 512, y: 478))
arrow.line(to: NSPoint(x: 564, y: 530))
arrow.lineWidth = 31; arrow.lineCapStyle = .round; arrow.lineJoinStyle = .round
NSColor.white.setStroke(); arrow.stroke()

try! image.representation(using: .png, properties: [:])!
    .write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
