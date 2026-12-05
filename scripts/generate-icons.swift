import AppKit
import CoreGraphics
import Foundation

// Usage: swift generate-icons.swift <output-resources-dir>
let args = CommandLine.arguments
let outDir = args.count > 1 ? args[1] : FileManager.default.currentDirectoryPath
let iconsetDir = (outDir as NSString).appendingPathComponent("AppIcon.iconset")

try? FileManager.default.createDirectory(atPath: outDir, withIntermediateDirectories: true)
try? FileManager.default.createDirectory(atPath: iconsetDir, withIntermediateDirectories: true)

func savePNG(_ image: NSImage, to path: String, pixelWidth: Int, pixelHeight: Int) throws {
    guard let rep = NSBitmapImageRep(
        bitmapDataPlanes: nil,
        pixelsWide: pixelWidth,
        pixelsHigh: pixelHeight,
        bitsPerSample: 8,
        samplesPerPixel: 4,
        hasAlpha: true,
        isPlanar: false,
        colorSpaceName: .deviceRGB,
        bytesPerRow: 0,
        bitsPerPixel: 0
    ) else {
        throw NSError(domain: "IconGen", code: 1, userInfo: [NSLocalizedDescriptionKey: "Bitmap alloc failed"])
    }
    rep.size = NSSize(width: pixelWidth, height: pixelHeight)
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    image.draw(in: NSRect(x: 0, y: 0, width: pixelWidth, height: pixelHeight),
               from: NSRect(origin: .zero, size: image.size),
               operation: .copy,
               fraction: 1.0)
    NSGraphicsContext.restoreGraphicsState()
    guard let png = rep.representation(using: .png, properties: [:]) else {
        throw NSError(domain: "IconGen", code: 2, userInfo: [NSLocalizedDescriptionKey: "PNG encode failed"])
    }
    try png.write(to: URL(fileURLWithPath: path))
}

func color(_ r: CGFloat, _ g: CGFloat, _ b: CGFloat, _ a: CGFloat = 1.0) -> CGColor {
    CGColor(srgbRed: r / 255.0, green: g / 255.0, blue: b / 255.0, alpha: a)
}

func squirclePath(rect: CGRect, radius: CGFloat) -> CGPath {
    // Smooth continuous-like rounded rect matching macOS Big Sur+ icon silhouette
    return CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil)
}

func renderAppIcon(size: Int) -> NSImage {
    let s = CGFloat(size)
    let img = NSImage(size: NSSize(width: s, height: s))
    img.lockFocus()
    guard let ctx = NSGraphicsContext.current?.cgContext else {
        img.unlockFocus()
        return img
    }

    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    ctx.setAllowsAntialiasing(true)
    ctx.setShouldAntialias(true)

    // macOS standard icon inset (~100/1024 padding on each side)
    let pad = s * (100.0 / 1024.0)
    let bodyRect = CGRect(x: pad, y: pad, width: s - pad * 2, height: s - pad * 2)
    let cornerR = bodyRect.width * 0.225
    let bodyPath = squirclePath(rect: bodyRect, radius: cornerR)

    // 1. Subtle outer drop shadow
    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0, height: -s * 0.018), blur: s * 0.04, color: color(0, 0, 0, 0.36))
    ctx.addPath(bodyPath)
    ctx.setFillColor(color(15, 23, 42))
    ctx.fillPath()
    ctx.restoreGState()

    // 2. Clip to squircle for background gradients and glows
    ctx.saveGState()
    ctx.addPath(bodyPath)
    ctx.clip()

    // Deep obsidian-navy base gradient
    let bgGrad = CGGradient(
        colorsSpace: cs,
        colors: [color(13, 19, 38), color(20, 24, 54), color(10, 15, 30)] as CFArray,
        locations: [0.0, 0.55, 1.0]
    )!
    ctx.drawLinearGradient(
        bgGrad,
        start: CGPoint(x: bodyRect.minX, y: bodyRect.maxY),
        end: CGPoint(x: bodyRect.maxX, y: bodyRect.minY),
        options: []
    )

    // Left WorkBuddy sapphire-cyan ambient glow
    let leftGlow = CGGradient(
        colorsSpace: cs,
        colors: [color(37, 99, 235, 0.42), color(14, 165, 233, 0.14), color(14, 165, 233, 0.0)] as CFArray,
        locations: [0.0, 0.45, 1.0]
    )!
    ctx.drawRadialGradient(
        leftGlow,
        startCenter: CGPoint(x: bodyRect.minX + bodyRect.width * 0.22, y: bodyRect.midY + bodyRect.height * 0.08),
        startRadius: 0,
        endCenter: CGPoint(x: bodyRect.minX + bodyRect.width * 0.22, y: bodyRect.midY + bodyRect.height * 0.08),
        endRadius: bodyRect.width * 0.65,
        options: []
    )

    // Right CodeBuddy violet-magenta ambient glow
    let rightGlow = CGGradient(
        colorsSpace: cs,
        colors: [color(147, 51, 234, 0.44), color(99, 102, 241, 0.14), color(99, 102, 241, 0.0)] as CFArray,
        locations: [0.0, 0.45, 1.0]
    )!
    ctx.drawRadialGradient(
        rightGlow,
        startCenter: CGPoint(x: bodyRect.maxX - bodyRect.width * 0.22, y: bodyRect.midY - bodyRect.height * 0.08),
        startRadius: 0,
        endCenter: CGPoint(x: bodyRect.maxX - bodyRect.width * 0.22, y: bodyRect.midY - bodyRect.height * 0.08),
        endRadius: bodyRect.width * 0.65,
        options: []
    )

    // Subtle top specular sheen
    let sheenGrad = CGGradient(
        colorsSpace: cs,
        colors: [color(255, 255, 255, 0.14), color(255, 255, 255, 0.0)] as CFArray,
        locations: [0.0, 1.0]
    )!
    ctx.drawLinearGradient(
        sheenGrad,
        start: CGPoint(x: bodyRect.midX, y: bodyRect.maxY),
        end: CGPoint(x: bodyRect.midX, y: bodyRect.maxY - bodyRect.height * 0.36),
        options: []
    )

    // 3. Subtle architectural ring / gateway halo in center
    let cx = bodyRect.midX
    let cy = bodyRect.midY
    let ringR = bodyRect.width * 0.30
    ctx.setStrokeColor(color(255, 255, 255, 0.10))
    ctx.setLineWidth(max(1.0, s * 0.008))
    ctx.strokeEllipse(in: CGRect(x: cx - ringR, y: cy - ringR, width: ringR * 2, height: ringR * 2))

    // 4. Dual converging channel arcs (Left = Blue/Cyan, Right = Violet/Indigo)
    let strokeW = max(2.0, s * 0.044)
    ctx.setLineCap(.round)
    ctx.setLineJoin(.round)

    // Left conduit path: starts at left node, curves monotonically into center hub
    let leftNode = CGPoint(x: cx - bodyRect.width * 0.28, y: cy + bodyRect.height * 0.15)
    let leftCtrl1 = CGPoint(x: cx - bodyRect.width * 0.15, y: cy + bodyRect.height * 0.15)
    let leftCtrl2 = CGPoint(x: cx - bodyRect.width * 0.11, y: cy)
    let centerPt = CGPoint(x: cx, y: cy)

    let leftLowerNode = CGPoint(x: cx - bodyRect.width * 0.28, y: cy - bodyRect.height * 0.15)
    let leftLowerCtrl1 = CGPoint(x: cx - bodyRect.width * 0.15, y: cy - bodyRect.height * 0.15)
    let leftLowerCtrl2 = CGPoint(x: cx - bodyRect.width * 0.11, y: cy)

    // Right conduit paths (merging/fanning out to represent unified gateway)
    let rightNode = CGPoint(x: cx + bodyRect.width * 0.28, y: cy)
    let rightTopNode = CGPoint(x: cx + bodyRect.width * 0.26, y: cy + bodyRect.height * 0.16)
    let rightBotNode = CGPoint(x: cx + bodyRect.width * 0.26, y: cy - bodyRect.height * 0.16)

    func drawGradientCurve(_ pathBuilder: (CGMutablePath) -> Void, grad: CGGradient, gradStart: CGPoint, gradEnd: CGPoint, glowColor: CGColor) {
        let p = CGMutablePath()
        pathBuilder(p)
        let stroked = p.copy(strokingWithWidth: strokeW, lineCap: .round, lineJoin: .round, miterLimit: 2)

        ctx.saveGState()
        ctx.setShadow(offset: .zero, blur: s * 0.028, color: glowColor)
        ctx.addPath(stroked)
        ctx.setFillColor(glowColor)
        ctx.fillPath()
        ctx.restoreGState()

        ctx.saveGState()
        ctx.addPath(stroked)
        ctx.clip()
        ctx.drawLinearGradient(grad, start: gradStart, end: gradEnd, options: [])
        ctx.restoreGState()
    }

    let leftLineGrad = CGGradient(
        colorsSpace: cs,
        colors: [color(56, 189, 248), color(59, 130, 246), color(52, 211, 153)] as CFArray,
        locations: [0.0, 0.55, 1.0]
    )!
    drawGradientCurve({ p in
        p.move(to: leftNode)
        p.addCurve(to: centerPt, control1: leftCtrl1, control2: leftCtrl2)
    }, grad: leftLineGrad, gradStart: CGPoint(x: leftNode.x, y: cy), gradEnd: centerPt, glowColor: color(56, 189, 248, 0.50))

    drawGradientCurve({ p in
        p.move(to: leftLowerNode)
        p.addCurve(to: centerPt, control1: leftLowerCtrl1, control2: leftLowerCtrl2)
    }, grad: leftLineGrad, gradStart: CGPoint(x: leftLowerNode.x, y: cy), gradEnd: centerPt, glowColor: color(59, 130, 246, 0.50))

    let rightLineGrad = CGGradient(
        colorsSpace: cs,
        colors: [color(52, 211, 153), color(139, 92, 246), color(217, 70, 239)] as CFArray,
        locations: [0.0, 0.5, 1.0]
    )!
    drawGradientCurve({ p in
        p.move(to: centerPt)
        p.addCurve(to: rightTopNode,
                   control1: CGPoint(x: cx + bodyRect.width * 0.11, y: cy),
                   control2: CGPoint(x: cx + bodyRect.width * 0.15, y: rightTopNode.y))
    }, grad: rightLineGrad, gradStart: centerPt, gradEnd: rightNode, glowColor: color(168, 85, 247, 0.50))

    drawGradientCurve({ p in
        p.move(to: centerPt)
        p.addLine(to: rightNode)
    }, grad: rightLineGrad, gradStart: centerPt, gradEnd: rightNode, glowColor: color(168, 85, 247, 0.50))

    drawGradientCurve({ p in
        p.move(to: centerPt)
        p.addCurve(to: rightBotNode,
                   control1: CGPoint(x: cx + bodyRect.width * 0.11, y: cy),
                   control2: CGPoint(x: cx + bodyRect.width * 0.15, y: rightBotNode.y))
    }, grad: rightLineGrad, gradStart: centerPt, gradEnd: rightNode, glowColor: color(168, 85, 247, 0.50))

    // 5. Endpoint nodes (subtle crisp dots)
    let endR = bodyRect.width * 0.036
    for (pt, col) in [
        (leftNode, color(125, 211, 252)),
        (leftLowerNode, color(96, 165, 250)),
        (rightTopNode, color(216, 180, 254)),
        (rightNode, color(232, 121, 249)),
        (rightBotNode, color(192, 132, 252)),
    ] {
        ctx.setFillColor(col)
        ctx.fillEllipse(in: CGRect(x: pt.x - endR, y: pt.y - endR, width: endR * 2, height: endR * 2))
    }

    // 6. Central Gateway Core (crisp luminous medallion + bolt/bridge glyph)
    let hubR = bodyRect.width * 0.155
    let hubRect = CGRect(x: cx - hubR, y: cy - hubR, width: hubR * 2, height: hubR * 2)

    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0, height: -s * 0.01), blur: s * 0.04, color: color(16, 185, 129, 0.55))
    ctx.addEllipse(in: hubRect)
    ctx.clip()
    let hubGrad = CGGradient(
        colorsSpace: cs,
        colors: [color(255, 255, 255), color(226, 232, 240)] as CFArray,
        locations: [0.0, 1.0]
    )!
    ctx.drawLinearGradient(hubGrad, start: CGPoint(x: cx, y: hubRect.maxY), end: CGPoint(x: cx, y: hubRect.minY), options: [])
    ctx.restoreGState()

    // Inner status ring inside hub
    let innerRingR = hubR * 0.80
    ctx.setStrokeColor(color(16, 185, 129, 0.45))
    ctx.setLineWidth(max(1.0, s * 0.012))
    ctx.strokeEllipse(in: CGRect(x: cx - innerRingR, y: cy - innerRingR, width: innerRingR * 2, height: innerRingR * 2))

    // Crisp dark-emerald lightning bolt inside central hub
    let bolt = CGMutablePath()
    let bW = hubR * 0.88
    let bH = hubR * 1.15
    bolt.move(to: CGPoint(x: cx + bW * 0.12, y: cy + bH * 0.50))
    bolt.addLine(to: CGPoint(x: cx - bW * 0.44, y: cy - bH * 0.05))
    bolt.addLine(to: CGPoint(x: cx - bW * 0.04, y: cy - bH * 0.05))
    bolt.addLine(to: CGPoint(x: cx - bW * 0.14, y: cy - bH * 0.50))
    bolt.addLine(to: CGPoint(x: cx + bW * 0.44, y: cy + bH * 0.06))
    bolt.addLine(to: CGPoint(x: cx + bW * 0.04, y: cy + bH * 0.06))
    bolt.closeSubpath()

    ctx.saveGState()
    ctx.addPath(bolt)
    ctx.clip()
    let boltGrad = CGGradient(
        colorsSpace: cs,
        colors: [color(5, 150, 105), color(37, 99, 235)] as CFArray,
        locations: [0.0, 1.0]
    )!
    ctx.drawLinearGradient(boltGrad, start: CGPoint(x: cx, y: cy + bH * 0.5), end: CGPoint(x: cx, y: cy - bH * 0.5), options: [])
    ctx.restoreGState()

    // 7. Crisp inner glass border around squircle
    ctx.addPath(bodyPath)
    ctx.setStrokeColor(color(255, 255, 255, 0.18))
    ctx.setLineWidth(max(1.0, s * 0.008))
    ctx.strokePath()

    ctx.restoreGState()
    img.unlockFocus()
    return img
}

func renderMenuBarIcon(pixelSize: Int, isHealthy: Bool) -> NSImage {
    let s = CGFloat(pixelSize)
    let img = NSImage(size: NSSize(width: s, height: s))
    img.lockFocus()
    guard let ctx = NSGraphicsContext.current?.cgContext else {
        img.unlockFocus()
        return img
    }

    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    ctx.setAllowsAntialiasing(true)
    ctx.setShouldAntialias(true)

    // Rounded badge centered with comfortable margin for 18pt menu bar slot
    let pad = s * 0.11
    let rect = CGRect(x: pad, y: pad, width: s - pad * 2, height: s - pad * 2)
    let radius = rect.width * 0.30
    let path = CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil)

    // Subtle dark outer stroke so the colored icon remains sharp on bright or dark menu bars
    ctx.saveGState()
    ctx.addPath(path)
    ctx.clip()

    let gradColors: [CGColor] = isHealthy
        ? [color(34, 197, 94), color(16, 185, 129)]   // Vivid Emerald Green
        : [color(248, 113, 113), color(220, 38, 38)] // Vivid Alert Red
    let grad = CGGradient(colorsSpace: cs, colors: gradColors as CFArray, locations: [0.0, 1.0])!
    ctx.drawLinearGradient(grad, start: CGPoint(x: rect.midX, y: rect.maxY), end: CGPoint(x: rect.midX, y: rect.minY), options: [])
    ctx.restoreGState()

    // Crisp subtle border
    ctx.addPath(path)
    ctx.setStrokeColor(isHealthy ? color(6, 95, 70, 0.45) : color(127, 29, 29, 0.50))
    ctx.setLineWidth(max(1.0, s * 0.045))
    ctx.strokePath()

    let cx = rect.midX
    let cy = rect.midY

    if isHealthy {
        // Crisp white gateway lightning bolt
        let bolt = CGMutablePath()
        let w = rect.width * 0.46
        let h = rect.height * 0.62
        bolt.move(to: CGPoint(x: cx + w * 0.14, y: cy + h * 0.50))
        bolt.addLine(to: CGPoint(x: cx - w * 0.48, y: cy - h * 0.04))
        bolt.addLine(to: CGPoint(x: cx - w * 0.03, y: cy - h * 0.04))
        bolt.addLine(to: CGPoint(x: cx - w * 0.14, y: cy - h * 0.50))
        bolt.addLine(to: CGPoint(x: cx + w * 0.48, y: cy + h * 0.05))
        bolt.addLine(to: CGPoint(x: cx + w * 0.03, y: cy + h * 0.05))
        bolt.closeSubpath()
        ctx.addPath(bolt)
        ctx.setFillColor(color(255, 255, 255))
        ctx.fillPath()
    } else {
        // Crisp white exclamation mark (unmistakable error / problem symbol)
        let barW = max(2.0, rect.width * 0.16)
        let barH = rect.height * 0.36
        let barRect = CGRect(x: cx - barW / 2, y: cy - rect.height * 0.04, width: barW, height: barH)
        let barPath = CGPath(roundedRect: barRect, cornerWidth: barW / 2, cornerHeight: barW / 2, transform: nil)
        ctx.addPath(barPath)
        ctx.setFillColor(color(255, 255, 255))
        ctx.fillPath()

        let dotR = max(1.2, rect.width * 0.095)
        let dotY = cy - rect.height * 0.24
        ctx.fillEllipse(in: CGRect(x: cx - dotR, y: dotY - dotR, width: dotR * 2, height: dotR * 2))
    }

    img.unlockFocus()
    return img
}

// Generate all required iconset sizes for AppIcon.icns
let iconsetSpecs: [(String, Int)] = [
    ("icon_16x16.png", 16),
    ("icon_16x16@2x.png", 32),
    ("icon_32x32.png", 32),
    ("icon_32x32@2x.png", 64),
    ("icon_128x128.png", 128),
    ("icon_128x128@2x.png", 256),
    ("icon_256x256.png", 256),
    ("icon_256x256@2x.png", 512),
    ("icon_512x512.png", 512),
    ("icon_512x512@2x.png", 1024),
]

for (name, px) in iconsetSpecs {
    let img = renderAppIcon(size: px)
    try savePNG(img, to: (iconsetDir as NSString).appendingPathComponent(name), pixelWidth: px, pixelHeight: px)
}

// Generate colored MenuBar icon assets (@1x = 18px, @2x = 36px)
for (baseName, healthy) in [("MenuBarNormal", true), ("MenuBarError", false)] {
    let img1x = renderMenuBarIcon(pixelSize: 18, isHealthy: healthy)
    try savePNG(img1x, to: (outDir as NSString).appendingPathComponent("\(baseName).png"), pixelWidth: 18, pixelHeight: 18)

    let img2x = renderMenuBarIcon(pixelSize: 36, isHealthy: healthy)
    try savePNG(img2x, to: (outDir as NSString).appendingPathComponent("\(baseName)@2x.png"), pixelWidth: 36, pixelHeight: 36)
}

print("Generated iconset + menubar PNGs in \(outDir)")
