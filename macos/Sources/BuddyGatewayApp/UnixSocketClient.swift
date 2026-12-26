import Foundation
import Darwin

enum SocketError: LocalizedError {
    case createFailed(Int32)
    case pathTooLong
    case connectFailed(Int32)
    case writeFailed(Int32)
    case readFailed
    case invalidHTTPResponse
    case httpError(Int, String)

    var errorDescription: String? {
        switch self {
        case .createFailed(let e): return "创建 Socket 失败 (errno \(e))"
        case .pathTooLong: return "Socket 路径过长"
        case .connectFailed: return "无法连接到本地内核，正在启动中..."
        case .writeFailed(let e): return "发送请求失败 (errno \(e))"
        case .readFailed: return "读取响应失败"
        case .invalidHTTPResponse: return "无效的 HTTP 响应"
        case .httpError(let code, let msg): return "HTTP \(code): \(msg)"
        }
    }
}

/// Minimal zero-dependency HTTP/1.1 client over a local 0600 Unix Domain Socket.
final class UnixSocketClient: @unchecked Sendable {
    let socketPath: String
    private let queue = DispatchQueue(label: "com.hdc.buddygateway.ipc", qos: .userInitiated, attributes: .concurrent)

    init(socketPath: String) {
        self.socketPath = socketPath
    }

    func request<T: Decodable>(
        method: String = "GET",
        path: String,
        body: Data? = nil,
        timeoutSec: Int = 35
    ) async throws -> T {
        let data = try await sendRaw(method: method, path: path, body: body, timeoutSec: timeoutSec)
        return try JSONDecoder().decode(T.self, from: data)
    }

    func sendRaw(method: String, path: String, body: Data? = nil, timeoutSec: Int = 35) async throws -> Data {
        try await withCheckedThrowingContinuation { cont in
            queue.async {
                do {
                    let result = try self.performSync(method: method, path: path, body: body, timeoutSec: timeoutSec)
                    cont.resume(returning: result)
                } catch {
                    cont.resume(throwing: error)
                }
            }
        }
    }

    private func performSync(method: String, path: String, body: Data?, timeoutSec: Int) throws -> Data {
        let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw SocketError.createFailed(errno) }
        defer { Darwin.close(fd) }

        var tv = timeval(tv_sec: timeoutSec, tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        var noSigPipe: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let pathBytes = Array(socketPath.utf8)
        let maxLen = MemoryLayout.size(ofValue: addr.sun_path)
        guard pathBytes.count < maxLen else { throw SocketError.pathTooLong }
        withUnsafeMutableBytes(of: &addr.sun_path) { buf in
            buf.copyBytes(from: pathBytes)
            buf[pathBytes.count] = 0
        }

        let connectRes = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
                Darwin.connect(fd, sockPtr, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard connectRes == 0 else { throw SocketError.connectFailed(errno) }

        let bodyData = body ?? Data()
        var headerStr = "\(method) \(path) HTTP/1.1\r\n"
        headerStr += "Host: localhost\r\n"
        headerStr += "Connection: close\r\n"
        if !bodyData.isEmpty {
            headerStr += "Content-Type: application/json\r\n"
            headerStr += "Content-Length: \(bodyData.count)\r\n"
        }
        headerStr += "\r\n"

        var payload = Data(headerStr.utf8)
        payload.append(bodyData)

        try payload.withUnsafeBytes { rawBuf in
            guard let base = rawBuf.baseAddress else { return }
            var sent = 0
            while sent < payload.count {
                let n = Darwin.send(fd, base.advanced(by: sent), payload.count - sent, 0)
                if n <= 0 { throw SocketError.writeFailed(errno) }
                sent += n
            }
        }

        var responseData = Data()
        var buf = [UInt8](repeating: 0, count: 16384)
        while true {
            let n = Darwin.recv(fd, &buf, buf.count, 0)
            if n > 0 {
                responseData.append(buf, count: n)
            } else if n == 0 {
                break
            } else {
                if errno == EINTR { continue }
                throw SocketError.readFailed
            }
        }

        let sep = Data([13, 10, 13, 10]) // \r\n\r\n
        guard let range = responseData.range(of: sep) else {
            throw SocketError.invalidHTTPResponse
        }
        let headStr = String(data: responseData.subdata(in: 0..<range.lowerBound), encoding: .utf8) ?? ""
        let rawBody = responseData.subdata(in: range.upperBound..<responseData.count)

        let lines = headStr.components(separatedBy: "\r\n")
        guard let statusLine = lines.first else { throw SocketError.invalidHTTPResponse }
        let statusParts = statusLine.split(separator: " ")
        let statusCode = statusParts.count >= 2 ? (Int(statusParts[1]) ?? 500) : 500

        let isChunked = lines.contains { $0.lowercased().contains("transfer-encoding:") && $0.lowercased().contains("chunked") }
        let decodedBody = isChunked ? decodeChunked(rawBody) : rawBody

        if statusCode >= 400 {
            let msg = String(data: decodedBody, encoding: .utf8) ?? "request failed"
            let detail = (try? JSONDecoder().decode(SimpleOKResponse.self, from: decodedBody))?.error ?? msg
            if detail.contains("address already in use") {
                throw SocketError.httpError(statusCode, "端口已被占用，原配置保留")
            }
            throw SocketError.httpError(statusCode, detail.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        return decodedBody
    }

    private func decodeChunked(_ data: Data) -> Data {
        var out = Data()
        var idx = data.startIndex
        let crlf = Data([13, 10])
        while idx < data.endIndex {
            guard let lineEnd = data.range(of: crlf, in: idx..<data.endIndex) else { break }
            let sizeStr = String(data: data.subdata(in: idx..<lineEnd.lowerBound), encoding: .utf8)?
                .split(separator: ";").first?
                .trimmingCharacters(in: .whitespacesAndNewlines) ?? "0"
            guard let chunkSize = Int(sizeStr, radix: 16), chunkSize > 0 else { break }
            let chunkStart = lineEnd.upperBound
            let chunkEnd = min(chunkStart + chunkSize, data.endIndex)
            out.append(data.subdata(in: chunkStart..<chunkEnd))
            idx = min(chunkEnd + 2, data.endIndex)
        }
        return out
    }
}
