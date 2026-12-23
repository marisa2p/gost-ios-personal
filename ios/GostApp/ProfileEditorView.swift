import SwiftUI

struct ProfileEditorView: View {
    @Environment(\.dismiss) private var dismiss
    @EnvironmentObject private var viewModel: AppViewModel

    @State private var draft: GostProfile
    @State private var validationResult: String?
    @State private var validationSucceeded = false
    let isNew: Bool
    let onSave: (GostProfile) -> Void

    init(profile: GostProfile, isNew: Bool, onSave: @escaping (GostProfile) -> Void) {
        _draft = State(initialValue: profile)
        self.isNew = isNew
        self.onSave = onSave
    }

    var body: some View {
        NavigationView {
            Form {
                Section("General") {
                    TextField("Profile Name", text: $draft.name)
                    Picker("Mode", selection: $draft.mode) {
                        ForEach(GostRunMode.availableCases) { mode in
                            Text(mode.title).tag(mode)
                        }
                    }
                    Text(draft.mode.summary)
                        .font(.caption)
                        .foregroundColor(.secondary)

                    Picker("Log Level", selection: $draft.logLevel) {
                        ForEach(["trace", "debug", "info", "warn", "error"], id: \.self) { level in
                            Text(level.uppercased()).tag(level)
                        }
                    }
                }

                Section("Configuration Format") {
                    Picker("Format", selection: $draft.configFormat) {
                        ForEach(GostConfigFormat.allCases) { format in
                            Text(format.title).tag(format)
                        }
                    }
                    .pickerStyle(.segmented)

                    if draft.configFormat == .cli {
                        VStack(alignment: .leading, spacing: 6) {
                            Text("Services (-L, one per line)")
                                .font(.caption.weight(.semibold))
                                .foregroundColor(.secondary)
                            TextEditor(text: $draft.servicesSpec)
                                .font(.system(.footnote, design: .monospaced))
                                .autocapitalization(.none)
                                .disableAutocorrection(true)
                                .frame(minHeight: 80)
                        }

                        VStack(alignment: .leading, spacing: 6) {
                            Text("Chain Nodes (-F, one per line, optional)")
                                .font(.caption.weight(.semibold))
                                .foregroundColor(.secondary)
                            TextEditor(text: $draft.nodesSpec)
                                .font(.system(.footnote, design: .monospaced))
                                .autocapitalization(.none)
                                .disableAutocorrection(true)
                                .frame(minHeight: 70)
                        }

                        TextField("Optional API Addr (e.g. 127.0.0.1:18080)", text: $draft.apiAddr)
                            .font(.system(.footnote, design: .monospaced))
                            .autocapitalization(.none)
                            .disableAutocorrection(true)

                        Button("Convert -L / -F → YAML") {
                            do {
                                draft.yamlConfig = try viewModel.convertCLIToYAML(
                                    servicesSpec: draft.servicesSpec,
                                    nodesSpec: draft.nodesSpec
                                )
                                draft.configFormat = .yaml
                                validationSucceeded = true
                                validationResult = "Converted to gost v3 YAML."
                            } catch {
                                validationSucceeded = false
                                validationResult = error.localizedDescription
                            }
                        }
                    } else {
                        VStack(alignment: .leading, spacing: 6) {
                            Text("gost.yml Configuration")
                                .font(.caption.weight(.semibold))
                                .foregroundColor(.secondary)
                            TextEditor(text: $draft.yamlConfig)
                                .font(.system(.footnote, design: .monospaced))
                                .autocapitalization(.none)
                                .disableAutocorrection(true)
                                .frame(minHeight: 220)
                        }
                    }

                    Button("Validate Configuration") {
                        validateDraft()
                    }

                    if let validationResult {
                        Text(validationResult)
                            .font(.caption)
                            .foregroundColor(validationSucceeded ? .green : .red)
                    }
                }

                if draft.mode == .vpnSystemProxy {
                    Section("iOS System Proxy (NEProxySettings)") {
                        TextField("Local Proxy Host", text: $draft.proxySettings.localHost)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        HStack {
                            Text("Local Proxy Port")
                            Spacer()
                            TextField("8080", value: $draft.proxySettings.httpPort, format: .number)
                                .keyboardType(.numberPad)
                                .multilineTextAlignment(.trailing)
                                .frame(width: 90)
                        }
                        Toggle("HTTP Proxy", isOn: $draft.proxySettings.enableHTTP)
                        Toggle("HTTPS Proxy", isOn: $draft.proxySettings.enableHTTPS)
                        Toggle("Exclude Simple Hostnames", isOn: $draft.proxySettings.excludeSimpleHostnames)
                        VStack(alignment: .leading, spacing: 4) {
                            Text("Bypass / Exception List")
                                .font(.caption)
                                .foregroundColor(.secondary)
                            TextField("localhost,127.0.0.1,*.local", text: $draft.proxySettings.exceptionList)
                                .font(.caption.monospaced())
                                .autocapitalization(.none)
                                .disableAutocorrection(true)
                        }
                    }
                }

                if draft.mode == .vpnGostTun {
                    Section("iOS TUN Settings (NEPacketTunnelFlow)") {
                        TextField("Remote TUN Server Address", text: $draft.tunSettings.serverAddress)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        TextField("Local IPv4 Address", text: $draft.tunSettings.localAddress)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        TextField("IPv4 Subnet Mask", text: $draft.tunSettings.subnetMask)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        HStack {
                            Text("MTU")
                            Spacer()
                            TextField("1350", value: $draft.tunSettings.mtu, format: .number)
                                .keyboardType(.numberPad)
                                .multilineTextAlignment(.trailing)
                                .frame(width: 90)
                        }
                        TextField("DNS Servers (comma-separated)", text: $draft.tunSettings.dnsServers)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        TextField("Included Routes (CIDR)", text: $draft.tunSettings.includedRoutes)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        TextField("Excluded Routes (CIDR)", text: $draft.tunSettings.excludedRoutes)
                            .autocapitalization(.none)
                            .disableAutocorrection(true)
                        Toggle("Enable IPv6", isOn: $draft.tunSettings.enableIPv6)
                        if draft.tunSettings.enableIPv6 {
                            TextField("IPv6 Address", text: $draft.tunSettings.ipv6Address)
                                .autocapitalization(.none)
                                .disableAutocorrection(true)
                            HStack {
                                Text("IPv6 Prefix Length")
                                Spacer()
                                TextField("64", value: $draft.tunSettings.ipv6PrefixLength, format: .number)
                                    .keyboardType(.numberPad)
                                    .multilineTextAlignment(.trailing)
                                    .frame(width: 90)
                            }
                        }
                    }
                }
            }
            .navigationTitle(isNew ? "New Profile" : "Edit Profile")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        draft.name = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
                        if draft.name.isEmpty { draft.name = "GOST Profile" }
                        draft.updatedAt = Date()
                        onSave(draft)
                        dismiss()
                    }
                }
            }
        }
    }

    private func validateDraft() {
        do {
            if draft.configFormat == .cli {
                let converted = try viewModel.convertCLIToYAML(
                    servicesSpec: draft.servicesSpec,
                    nodesSpec: draft.nodesSpec
                )
                try viewModel.validateYAML(converted)
            } else {
                try viewModel.validateYAML(draft.yamlConfig)
            }
            validationSucceeded = true
            validationResult = "Configuration is valid for gost \(GostConstants.gostVersion)."
        } catch {
            validationSucceeded = false
            validationResult = error.localizedDescription
        }
    }
}
