import AppKit
import PochiDisplayCore
import WebKit

/// renderer を読み込む WebView。ネイティブを呼ぶブリッジは作らない (docs/decisions/0008)。
@MainActor
final class RendererView: NSObject, WKNavigationDelegate, WKUIDelegate {
    let webView: WKWebView
    private let url: URL
    private let rule: NavigationRule
    private var backoff = RetryBackoff()
    private var retry: Timer?

    init(settings: DisplaySettings) {
        let resolved = RendererURL.resolve(
            agentURL: settings.agentURL, rendererURL: settings.rendererURL, mock: settings.mock)
        for problem in resolved.problems { logger.error("\(problem, privacy: .public)") }
        url = resolved.url
        rule = NavigationRule(renderer: url)

        let configuration = WKWebViewConfiguration()
        // 状態は毎回エージェントから読むので、何も残さない
        configuration.websiteDataStore = .nonPersistent()
        let root = (Bundle.main.resourceURL ?? Bundle.main.bundleURL).appending(path: "renderer")
        configuration.setURLSchemeHandler(
            RendererSchemeHandler(bundle: RendererBundle(root: root)), forURLScheme: RendererBundle.scheme)
        webView = WKWebView(frame: .zero, configuration: configuration)
        super.init()
        webView.navigationDelegate = self
        webView.uiDelegate = self
        // 読み込むまでの間に白い画面を見せない
        webView.underPageBackgroundColor = .black
        load()
    }

    func close() {
        retry?.invalidate()
        webView.stopLoading()
        webView.navigationDelegate = nil
        webView.uiDelegate = nil
    }

    private func load() {
        webView.load(URLRequest(url: url))
    }

    private func reloadLater(_ reason: String) {
        let delay = backoff.delay(failedAt: Date())
        logger.error("\(reason, privacy: .public)。\(delay) 秒後に読み直します")
        retry?.invalidate()
        retry = Timer.scheduledTimer(withTimeInterval: delay, repeats: false) { [weak self] _ in
            MainActor.assumeIsolated { self?.load() }
        }
    }

    // MARK: - WKNavigationDelegate

    func webView(
        _ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction
    ) async -> WKNavigationActionPolicy {
        guard let target = navigationAction.request.url else { return .cancel }
        if rule.allows(target, isMainFrame: navigationAction.targetFrame?.isMainFrame ?? true) { return .allow }
        logger.notice("renderer の外への移動を断りました: \(target.absoluteString, privacy: .public)")
        return .cancel
    }

    func webView(
        _ webView: WKWebView, decidePolicyFor navigationResponse: WKNavigationResponse
    ) async -> WKNavigationResponsePolicy {
        if navigationResponse.isForMainFrame, let response = navigationResponse.response as? HTTPURLResponse,
            response.statusCode != 200
        {
            // 断ると didFailProvisionalNavigation に来るので、そこで読み直す
            logger.error("renderer を読めません: HTTP \(response.statusCode)")
            return .cancel
        }
        return .allow
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        reloadLater("描画プロセスが落ちました")
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        reloadLater("renderer を読み込めません: \(error.localizedDescription)")
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        reloadLater("renderer の読み込みが途中で止まりました: \(error.localizedDescription)")
    }

    // MARK: - WKUIDelegate

    /// 新しいウィンドウは開かない。
    func webView(
        _ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
        for navigationAction: WKNavigationAction, windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        nil
    }
}

/// 同梱の renderer を `pochi://app/` で配る。
@MainActor
final class RendererSchemeHandler: NSObject, WKURLSchemeHandler {
    private let bundle: RendererBundle

    init(bundle: RendererBundle) {
        self.bundle = bundle
    }

    // 同梱の小さなファイルだけなので、その場で読み切って返す (途中で止められることがない)
    func webView(_ webView: WKWebView, start task: any WKURLSchemeTask) {
        guard let url = task.request.url else {
            task.didFailWithError(URLError(.badURL))
            return
        }
        let file = bundle.file(for: url)
        if file == nil { logger.error("同梱の renderer にありません: \(url.path(), privacy: .public)") }
        let response = HTTPURLResponse(
            url: url, statusCode: file == nil ? 404 : 200, httpVersion: "HTTP/1.1",
            headerFields: [
                "Content-Type": file?.contentType ?? "text/plain; charset=utf-8",
                "Cache-Control": "no-cache",
                "X-Content-Type-Options": "nosniff",
            ])!
        task.didReceive(response)
        task.didReceive(file?.data ?? Data())
        task.didFinish()
    }

    func webView(_ webView: WKWebView, stop task: any WKURLSchemeTask) {}
}
