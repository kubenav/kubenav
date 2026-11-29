import UIKit
import Flutter

@main
@objc class AppDelegate: FlutterAppDelegate, FlutterImplicitEngineDelegate {
  override func application(_ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {
    return super.application(application, didFinishLaunchingWithOptions: launchOptions)
  }

  // All plugins must be registered here and not in the "application" function
  // above. Calling "registrar(forPlugin:)" before the scene is connected
  // creates the Flutter engine too early, which results in a frozen splash
  // screen on the inner display of the iPhone Duo, see
  // https://github.com/flutter/flutter/issues/195401.
  func didInitializeImplicitFlutterEngine(_ engineBridge: FlutterImplicitEngineBridge) {
    GeneratedPluginRegistrant.register(with: engineBridge.pluginRegistry)
    KubenavPlugin.register(with: engineBridge.pluginRegistry.registrar(forPlugin: "io.kubenav.kubenav")!)
  }
}
