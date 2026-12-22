import AppKit
import WebKit

/// Shows Nikon's own login page and picks up the tokens the page receives.
/// The app never sees the password.
@MainActor
final class LoginWindow: NSObject {
    static let shared = LoginWindow()

    private static let page = URL(string: "https://imagingcloud.nikon.com/transfer/list/")!
    private static let userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) "
        + "AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15"

    private var window: NSWindow?

    func show() {
        if window == nil { window = makeWindow() }
        NSApp.activate(ignoringOtherApps: true)
        window?.makeKeyAndOrderFront(nil)
    }

    private func makeWindow() -> NSWindow {
        let config = WKWebViewConfiguration()
        config.userContentController.add(self, name: "login")
        config.userContentController.addUserScript(WKUserScript(
            source: Self.script, injectionTime: .atDocumentStart, forMainFrameOnly: false))

        let web = WKWebView(frame: NSRect(x: 0, y: 0, width: 900, height: 760), configuration: config)
        web.customUserAgent = Self.userAgent
        web.uiDelegate = self
        web.load(URLRequest(url: Self.page))

        let window = NSWindow(contentRect: web.frame, styleMask: [.titled, .closable, .resizable],
                              backing: .buffered, defer: false)
        window.title = "Log in to Nikon Imaging Cloud"
        window.contentView = web
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.center()
        return window
    }

    private func finish(_ login: Login) {
        window?.close()
        Task {
            await Drive.shared.disconnect()
            do {
                try login.save()
                Drive.shared.connect(openFinder: true)
            } catch {
                Drive.shared.fail("Could not save the login: \(error.localizedDescription)")
            }
        }
    }

    /// Reports tokens from token responses, and from a session the page already
    /// had stored (in which case it makes no token request).
    private static let script = """
    (function () {
      function report(p) {
        if (p && typeof p.access_token === 'string' && typeof p.refresh_token === 'string')
          window.webkit.messageHandlers.login.postMessage(
            { access_token: p.access_token, refresh_token: p.refresh_token });
      }
      function parse(text) { try { report(JSON.parse(text)); } catch (e) {} }
      function isToken(url) { return String(url).indexOf('openid-connect/token') !== -1; }

      var realFetch = window.fetch;
      window.fetch = function (input) {
        var url = (input && input.url) || input;
        var result = realFetch.apply(this, arguments);
        if (isToken(url)) result.then(function (r) { return r.clone().text(); }).then(parse, function () {});
        return result;
      };
      var realOpen = XMLHttpRequest.prototype.open;
      XMLHttpRequest.prototype.open = function (method, url) {
        if (isToken(url)) this.addEventListener('load', function () {
          if (this.responseType === 'json') report(this.response); else parse(this.responseText);
        });
        return realOpen.apply(this, arguments);
      };
      setInterval(function () {
        [localStorage, sessionStorage].forEach(function (store) {
          for (var i = 0; i < store.length; i++) parse(store.getItem(store.key(i)));
        });
      }, 2000);
    })();
    """
}

extension LoginWindow: WKScriptMessageHandler {
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        let origin = message.frameInfo.securityOrigin
        guard window != nil, origin.protocol == "https",
              origin.host == "nikon.com" || origin.host.hasSuffix(".nikon.com"),
              let body = message.body as? [String: String],
              let login = Login(accessToken: body["access_token"] ?? "",
                                refreshToken: body["refresh_token"] ?? "")
        else { return }
        finish(login)
    }
}

extension LoginWindow: WKUIDelegate {
    /// Open links meant for a new window in the same one.
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        webView.load(action.request)
        return nil
    }
}

extension LoginWindow: NSWindowDelegate {
    func windowWillClose(_ notification: Notification) {
        // Stop the page, which would otherwise keep renewing (and so replace) the tokens.
        if let web = window?.contentView as? WKWebView {
            web.stopLoading()
            web.configuration.userContentController.removeAllScriptMessageHandlers()
            web.loadHTMLString("", baseURL: nil)
        }
        window?.delegate = nil
        window = nil
    }
}
