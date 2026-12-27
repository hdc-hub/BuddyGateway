import AppKit
import Foundation

// Renders the light 640x400 DMG background: app icon area on the left,
// applications folder area on the right, green arrow between them and the
// caption "将 BuddyGateway 拖入应用程序文件夹" at the bottom.
let args = CommandLine.arguments
guard args.count == 3, let width = Int(args[1]), let height = Int(args[2]) else {
    fputs("usage: make-dmg-background.swift WIDTH HEIGHT\n", stderr)
    exit(2)
}
let size = NSSize(width: width, height: height)
let image = NSImage(size: size)
image.lockFocus()
let ctx = NSGraphicsContext.current!.cgContext

// Light background with a subtle top-to-bottom tint.
NSColor(calibratedRed: 0.965, green: 0.975, blue: 0.985, alpha: 1).setFill()
NSBezierPath(rect: NSRect(origin: .zero, size: size)).fill()
let gradient = NSGradient(starting: NSColor(calibratedRed: 0.985, green: 0.990, blue: 0.997, alpha: 1),
                          ending: NSColor(calibratedRed: 0.925, green: 0.945, blue: 0.965, alpha: 1))!
gradient.draw(in: NSRect(origin: .zero, size: size), angle: -90)

// Soft rounded card outline around the two drop targets.
let cardRect = NSRect(x: 36, y: 86, width: CGFloat(width) - 72, height: CGFloat(height) - 150)
let card = NSBezierPath(roundedRect: cardRect, xRadius: 22, yRadius: 22)
NSColor(calibratedWhite: 1, alpha: 0.72).setFill()
card.fill()
NSColor(calibratedRed: 0.78, green: 0.82, blue: 0.87, alpha: 1).setStroke()
card.lineWidth = 1.5
card.stroke()

// Green arrow in the middle pointing from the app to the Applications folder.
let arrowY: CGFloat = 196
let arrow = NSBezierPath()
arrow.move(to: NSPoint(x: 286, y: arrowY))
arrow.line(to: NSPoint(x: 338, y: arrowY))
arrow.lineWidth = 7
arrow.lineCapStyle = .round
NSColor(calibratedRed: 0.10, green: 0.64, blue: 0.32, alpha: 1).setStroke()
arrow.stroke()
let head = NSBezierPath()
head.move(to: NSPoint(x: 330, y: arrowY + 15))
head.line(to: NSPoint(x: 352, y: arrowY))
head.line(to: NSPoint(x: 330, y: arrowY - 15))
head.close()
NSColor(calibratedRed: 0.10, green: 0.64, blue: 0.32, alpha: 1).setFill()
head.fill()

// Caption text.
let paragraph = NSMutableParagraphStyle()
paragraph.alignment = .center
let font = NSFont(name: "PingFangSC-Medium", size: 16) ?? NSFont.systemFont(ofSize: 16, weight: .medium)
let attrs: [NSAttributedString.Key: Any] = [
    .font: font,
    .foregroundColor: NSColor(calibratedRed: 0.14, green: 0.19, blue: 0.26, alpha: 1),
    .paragraphStyle: paragraph,
]
let caption = "将 BuddyGateway 拖入应用程序文件夹"
let textRect = NSRect(x: 0, y: 36, width: CGFloat(width), height: 30)
(caption as NSString).draw(in: textRect, withAttributes: attrs)
image.unlockFocus()

guard let tiff = image.tiffRepresentation,
      let rep = NSBitmapImageRep(data: tiff),
      let png = rep.representation(using: .png, properties: [:]) else {
    fputs("failed to render background\n", stderr)
    exit(1)
}
FileHandle.standardOutput.write(png)
