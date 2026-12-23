import SwiftUI
import UIKit

struct SettingsView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    @State private var showImportSheet = false
    @State private var importText = ""

    var body: some View {
        NavigationView {
            Form {
                Section("Runtime") {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack {
                            Text("Go Soft Memory Limit")
                            Spacer()
                            Text("\(viewModel.memoryLimitMB) MiB")
                                .foregroundColor(.secondary)
                                .monospacedDigit()
                        }
                        Slider(
                            value: Binding(
                                get: { Double(viewModel.memoryLimitMB) },
                                set: { viewModel.memoryLimitMB = Int($0) }
                            ),
                            in: 24...44,
                            step: 2
                        )
                        Text("iOS PacketTunnel extensions are terminated by Jetsam near 50 MiB. Keeping Go's soft limit around 34–38 MiB provides headroom.")
                            .font(.caption)
                            .foregroundColor(.secondary)
                    }

                    Picker("Default Log Level", selection: $viewModel.defaultLogLevel) {
                        ForEach(["trace", "debug", "info", "warn", "error"], id: \.self) { level in
                            Text(level.uppercased()).tag(level)
                        }
                    }
                }

                Section("Profiles Backup") {
                    Button("Copy Profiles JSON") {
                        if let text = viewModel.exportProfilesJSON() {
                            UIPasteboard.general.string = text
                            viewModel.alertMessage = "Exported \(viewModel.profiles.count) profile(s) to clipboard."
                        }
                    }
                    Button("Import Profiles JSON") {
                        importText = ""
                        showImportSheet = true
                    }
                    Button("Restore Preset Templates") {
                        viewModel.restorePresets()
                    }
                }

                Section("Platform Notes") {
                    noteRow(title: "Upstream Core", value: "go-gost/gost v\(GostConstants.gostVersion)")
                    noteRow(title: "Edition", value: GostConstants.isPersonalBuild ? "Personal (Local Only)" : "Full (VPN + Local)")
                    if !GostConstants.isPersonalBuild {
                        noteRow(title: "App Group", value: GostConstants.appGroupID)
                    }
                    VStack(alignment: .leading, spacing: 6) {
                        Text("iPhone Usage Tips")
                            .font(.subheadline.weight(.semibold))
                        Text("• Local Proxy runs without Network Extension entitlements (works with free Apple ID via Sideloadly, AltStore, or Xcode Personal Team).\n• To route Wi-Fi HTTP/HTTPS traffic through Local Proxy: Settings → Wi-Fi → (i) → Configure Proxy → Manual → 127.0.0.1:8080.\n• VPN System Proxy uses NEProxySettings (HTTP/HTTPS) and requires a paid Apple Developer account.\n• VPN GOST TUN bridges raw IPv4/IPv6 packets with gost's L3 tun server protocol.")
                            .font(.caption)
                            .foregroundColor(.secondary)
                    }
                    .padding(.vertical, 4)
                }
            }
            .navigationTitle("Settings")
            .sheet(isPresented: $showImportSheet) {
                NavigationView {
                    VStack(alignment: .leading, spacing: 12) {
                        Text("Paste exported profiles JSON below:")
                            .font(.subheadline)
                            .foregroundColor(.secondary)
                        TextEditor(text: $importText)
                            .font(.system(.caption, design: .monospaced))
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                            .overlay(
                                RoundedRectangle(cornerRadius: 8)
                                    .stroke(Color(.separator), lineWidth: 1)
                            )
                    }
                    .padding()
                    .navigationTitle("Import JSON")
                    .toolbar {
                        ToolbarItem(placement: .cancellationAction) {
                            Button("Cancel") { showImportSheet = false }
                        }
                        ToolbarItem(placement: .confirmationAction) {
                            Button("Import") {
                                viewModel.importProfilesJSON(importText)
                                showImportSheet = false
                            }
                            .disabled(importText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                        }
                    }
                }
            }
        }
        .navigationViewStyle(.stack)
    }

    private func noteRow(title: String, value: String) -> some View {
        HStack {
            Text(title)
            Spacer()
            Text(value)
                .font(.caption.monospaced())
                .foregroundColor(.secondary)
        }
    }
}
