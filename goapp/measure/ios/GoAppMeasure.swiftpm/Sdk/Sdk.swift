// The three protocols of the URnetwork sdk that the app's web engine speaks (sidecar_go_app_engine.go), as gomobile gives
// them to Swift, so that the app's own file compiles here without the sdk.
import Foundation

@objc public protocol SdkGoAppEngineListenerProtocol: NSObjectProtocol {
    func received(_ message: Data?)
    func ended(_ reason: String?)
}

@objc public protocol SdkGoAppEngineProtocol: NSObjectProtocol {
    func send(_ message: Data?)
    func close()
}

@objc public protocol SdkGoAppEngineHostProtocol: NSObjectProtocol {
    func hasGoToolchain() -> Bool
    func openGoAppEngine(
        _ page: Data?, toolchain: Bool, listener: SdkGoAppEngineListenerProtocol?
    ) -> SdkGoAppEngineProtocol?
}
