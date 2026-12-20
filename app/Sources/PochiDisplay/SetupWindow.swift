import AppKit
import PochiDisplayCore
import SwiftUI

@MainActor
final class SetupWindow {
    static let pending = "pochi.setup.pending"
    static let preview = UserDefaults.standard.bool(forKey: "setupPreview") && SetupClient.team == nil
    static var available: Bool {
        NSUserName() != "pochi-display"
            && (preview || SetupClient.team != nil && Bundle.main.bundlePath == "/Applications/pochi.app")
    }
    static var launch: SetupLaunch {
        if preview { return .new }
        return SetupLaunch.decide(
            binary: .probe("/usr/local/bin/pochi", directory: false),
            data: .probe("/var/pochi", directory: true),
            pending: UserDefaults.standard.bool(forKey: pending))
    }

    let window: NSWindow

    init(launch: SetupLaunch, finish: @escaping (Bool) -> Void) {
        let window = NSWindow(
            contentRect: .zero, styleMask: [.titled, .closable, .miniaturizable], backing: .buffered,
            defer: false)
        self.window = window
        window.title = "pochi のセットアップ"
        window.isReleasedWhenClosed = false
        let controller = NSHostingController(
            rootView: SetupView(launch: launch) { [weak window] show in
                window?.close()
                finish(show)
            })
        controller.sizingOptions = [.preferredContentSize, .minSize, .maxSize]
        window.contentViewController = controller
        window.setContentSize(controller.view.fittingSize)
        window.center()
    }
    func show() {
        window.makeKeyAndOrderFront(nil)
        if !Self.preview { NSApp.activate() }
    }
}

private enum DisplayChoice: String, CaseIterable {
    case runner = "ランナーのみ"
    case normal = "ランナーと通常表示"
    case kiosk = "ランナーと常時表示（専用ユーザー）"
}

@MainActor
private struct SetupView: View {
    let launch: SetupLaunch
    let finish: (Bool) -> Void
    @State private var org = ""
    @State private var choice: DisplayChoice = .normal
    @State private var flow = SetupFlow()
    @State private var client = SetupClient()
    @State private var running = false
    @State private var completed = false
    @State private var message = ""
    @State private var displayOnly = false
    @State private var accountName = ""
    @State private var needLogin = false
    @State private var login: Process?

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            Label("この Mac をランナーにする", systemImage: "pawprint.fill")
                .font(.title.bold()).foregroundStyle(Color.primary)
            if launch == .unknown || launch == .installed {
                Text(
                    launch == .installed
                        ? "導入済みの本体とデータがあります。通常の表示はそのまま使えます。"
                        : "導入状態を確認できません。ファイルを削除せず、途中で止まった場合だけ同じ組織で再試行してください。"
                )
                .foregroundStyle(.secondary)
            }
            VStack(alignment: .leading, spacing: 10) {
                Text("GitHub の組織名").font(.headline)
                TextField("例　my-lab", text: $org)
                    .textFieldStyle(.roundedBorder).controlSize(.large).autocorrectionDisabled()
                if !org.isEmpty && !SetupFlow.valid(org) {
                    Text("組織名だけを半角英数字とハイフンで入力してください。").foregroundStyle(.red)
                }
                Picker("表示方法", selection: $choice) {
                    ForEach(DisplayChoice.allCases, id: \.self) { item in Text(item.rawValue).tag(item) }
                }.pickerStyle(.radioGroup).labelsHidden().accessibilityLabel("表示方法")
            }.disabled(running || completed || needLogin || displayOnly)
            Divider()
            Text("本体と不足している開発ツール（Homebrew、gh など）を入れます。ジョブ用と監視用のアカウント、GitHub App、非公開の設定リポジトリを用意します。")
                .fixedSize(horizontal: false, vertical: true)
            if choice == .kiosk {
                Text("専用の標準ユーザー pochi-display でログインすると全画面になります。自動ログインの設定は変えません。").foregroundStyle(
                    .secondary)
            }
            HStack(alignment: .top, spacing: 10) {
                if running { ProgressView().controlSize(.small) }
                Text(message.isEmpty ? "Mac の管理者認証と、ブラウザでの GitHub の承認が必要です。" : message)
                    .fixedSize(horizontal: false, vertical: true).accessibilityIdentifier("setup-status")
            }.frame(maxWidth: .infinity, minHeight: 50, alignment: .topLeading)
            if !accountName.isEmpty && !completed {
                Text("フルネーム　" + accountName).monospaced().textSelection(.enabled)
                Text("アカウント名　pochi-display").monospaced().textSelection(.enabled)
                Button("「ユーザとグループ」を開く") {
                    NSWorkspace.shared.open(
                        URL(string: "x-apple.systempreferences:com.apple.Users-Groups-Settings.extension")!)
                }.disabled(running)
            }
            HStack {
                if !running && !completed {
                    Button("あとで") { finish(false) }
                }
                Spacer()
                if completed {
                    Button(choice == .normal ? "表示を開始" : "閉じる") { finish(choice == .normal) }
                        .keyboardShortcut(.defaultAction)
                } else if needLogin {
                    Button("GitHub にログイン") { signIn() }.disabled(running)
                } else {
                    Button(message.isEmpty && launch == .new ? "セットアップを開始" : "もう一度確認する") { start() }
                        .keyboardShortcut(.defaultAction).disabled(
                            running || !SetupFlow.valid(org) || SetupWindow.preview)
                }
            }
        }.padding(28).frame(width: 510).background(Color(nsColor: .windowBackgroundColor))
            .onAppear {
                if launch == .resume {
                    choice =
                        DisplayChoice(
                            rawValue: UserDefaults.standard.string(forKey: "pochi.setup.display") ?? "")
                        ?? .normal
                    message = "前回の導入を再開できます。同じ組織名を入力してください。"
                }
            }
    }

    private func start() {
        guard !running, !SetupWindow.preview else { return }
        UserDefaults.standard.set(true, forKey: SetupWindow.pending)
        UserDefaults.standard.set(choice.rawValue, forKey: "pochi.setup.display")
        running = true
        message = "macOS の承認を確認しています。"
        flow = SetupFlow()
        client.start(org: org, kiosk: choice == .kiosk, displayOnly: displayOnly) { line in
            if choice == .kiosk && SetupFlow.enrollment(line) {
                accountName = line
                return
            }
            flow.accept(line)
            switch flow.event {
            case .check: message = "登録先と現在の設定を確認しています。"
            case .install: message = "pochi 本体をインストールしています。"
            case .environment: message = "開発ツールを準備しています。Apple の画面が開いたらインストールを許可してください。"
            case .github: message = "ブラウザで GitHub App の作成とインストールを承認し、対象に設定リポジトリを選んでください。"
            case .verify: message = "設定の同期とランナーの接続を確認しています。"
            case .done: message = "ランナーはオンラインです。表示の準備を確認しています。"
            default: break
            }
        } completion: { code in
            running = false
            if flow.succeeded(exitCode: code) || (displayOnly && code == 0) {
                UserDefaults.standard.removeObject(forKey: SetupWindow.pending)
                completed = true
                message =
                    choice == .kiosk
                    ? "ランナーはオンラインです。pochi-display でログインしてください。" : "ランナーはオンラインです。アプリを終了してもジョブを受け取れます。"
                return
            }
            switch code {
            case 2: message = "管理者の承認または署名を確認できません。管理者のアカウントでやり直してください。"
            case 3:
                displayOnly = true
                message = "ランナーの確認は完了しました。専用アカウントの種類・名前、または表示アプリの取得先への接続を確認してください。"
            case 6:
                displayOnly = true
                message =
                    "ランナーの確認は完了しました。システム設定で次の名前の標準ユーザーを新しく追加し、戻って再確認してください。フルネームは確認後に pochi display に変わります。"
            case 4: message = "導入用ヘルパーを登録できません。pochi を終了し、「アプリケーション」から開き直して再試行してください。"
            case 5: message = "システム設定の「ログイン項目と機能拡張」で pochi のバックグラウンド実行を許可してから、もう一度確認してください。"
            default: handleStop()
            }
        }
    }

    private func handleStop() {
        switch flow.event {
        case .login:
            needLogin = true
            message = "ブラウザで GitHub にログインします。一時コードをクリップボードにコピーします。"
        case .busy: message = "ほかのセットアップが終わってから再試行してください。"
        case .invalid: message = "組織名または登録済みの組織との一致を確認してください。"
        case .conflict: message = "本体が異なるか、置き場を確認できません。本体と同じ配布版を開いてください。"
        default:
            switch flow.stage {
            case .environment: message = "開発ツールの準備が止まりました。ネットワークとインストールの許可を確認してください。"
            case .github: message = "GitHub の初期設定が止まりました。ブラウザで組織の権限と App の承認状況を確認してください。"
            case .verify: message = "ランナーの接続を確認できません。ネットワークと組織のランナー一覧を確認してください。"
            default: message = "導入を完了できませんでした。管理者の権限とアプリの配置を確認してください。"
            }
        }
    }

    // gh は本人のセッションで動かす。トークンやワンタイムコードはアプリが読み取らない。
    private func signIn() {
        guard !running, !SetupWindow.preview else { return }
        let task = Process()
        let paths = ["/opt/homebrew/bin/gh", "/usr/local/bin/gh"]
        guard let path = paths.first(where: FileManager.default.isExecutableFile(atPath:)) else {
            needLogin = false
            message = "GitHub CLI が見つかりません。開発ツールの準備からやり直してください。"
            return
        }
        task.executableURL = URL(fileURLWithPath: path)
        task.arguments = [
            "auth", "login", "--hostname", "github.com", "--web", "--clipboard", "--git-protocol",
            "https", "--skip-ssh-key",
        ]
        task.standardInput = FileHandle.nullDevice
        task.standardOutput = FileHandle.nullDevice
        task.standardError = FileHandle.nullDevice
        task.terminationHandler = { process in
            DispatchQueue.main.async {
                login = nil
                running = false
                needLogin = process.terminationStatus != 0
                message = needLogin ? "GitHub の認証を完了できませんでした。" : "ログインしました。セットアップを再開できます。"
            }
        }
        do {
            login = task
            try task.run()
            running = true
            message = "GitHub の画面で一時コードを貼り付けて承認してください。"
        } catch {
            login = nil
            message = "GitHub CLI を起動できません。"
        }
    }
}
