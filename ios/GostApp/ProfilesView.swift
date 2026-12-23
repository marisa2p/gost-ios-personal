import SwiftUI

struct ProfilesView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    @State private var editingProfile: GostProfile?
    @State private var isCreatingNew = false
    @State private var showPresets = false

    var body: some View {
        NavigationView {
            List {
                ForEach(viewModel.profiles) { profile in
                    Button {
                        editingProfile = profile
                    } label: {
                        HStack(spacing: 12) {
                            Image(systemName: profile.id == viewModel.activeProfileID ? "checkmark.circle.fill" : "circle")
                                .foregroundColor(profile.id == viewModel.activeProfileID ? .accentColor : .secondary)
                                .onTapGesture {
                                    if !viewModel.isActive && !viewModel.isTransitioning {
                                        viewModel.selectProfile(profile)
                                    }
                                }

                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 6) {
                                    Text(profile.name)
                                        .font(.headline)
                                        .foregroundColor(.primary)
                                    Text(profile.mode.shortBadge)
                                        .font(.caption2.weight(.bold))
                                        .padding(.horizontal, 6)
                                        .padding(.vertical, 2)
                                        .background(Color.accentColor.opacity(0.14))
                                        .foregroundColor(.accentColor)
                                        .cornerRadius(5)
                                }
                                Text(previewLine(for: profile))
                                    .font(.caption.monospaced())
                                    .foregroundColor(.secondary)
                                    .lineLimit(1)
                            }
                            Spacer()
                            Image(systemName: "chevron.right")
                                .font(.caption)
                                .foregroundColor(.secondary)
                        }
                        .padding(.vertical, 4)
                    }
                    .swipeActions(edge: .leading) {
                        Button {
                            viewModel.selectProfile(profile)
                        } label: {
                            Label("Activate", systemImage: "checkmark")
                        }
                        .tint(.accentColor)

                        Button {
                            viewModel.duplicateProfile(profile)
                        } label: {
                            Label("Duplicate", systemImage: "plus.square.on.square")
                        }
                        .tint(.indigo)
                    }
                }
                .onDelete(perform: viewModel.deleteProfiles)
            }
            .navigationTitle("Profiles")
            .toolbar {
                ToolbarItem(placement: .navigationBarLeading) {
                    Button {
                        showPresets = true
                    } label: {
                        Label("Templates", systemImage: "doc.on.doc")
                    }
                }
                ToolbarItem(placement: .navigationBarTrailing) {
                    Button {
                        isCreatingNew = true
                    } label: {
                        Image(systemName: "plus")
                    }
                }
            }
            .sheet(item: $editingProfile) { profile in
                ProfileEditorView(profile: profile, isNew: false) { updated in
                    viewModel.saveProfile(updated)
                }
            }
            .sheet(isPresented: $isCreatingNew) {
                ProfileEditorView(
                    profile: GostProfile(
                        name: "New GOST Profile",
                        mode: .localProxy,
                        configFormat: .cli,
                        servicesSpec: "http://127.0.0.1:8080"
                    ),
                    isNew: true
                ) { created in
                    viewModel.saveProfile(created)
                }
            }
            .confirmationDialog("Add from Preset", isPresented: $showPresets, titleVisibility: .visible) {
                ForEach(GostProfile.presets) { preset in
                    Button("\(preset.name) (\(preset.mode.shortBadge))") {
                        var copy = preset
                        copy.id = UUID()
                        copy.updatedAt = Date()
                        viewModel.saveProfile(copy)
                    }
                }
                Button("Cancel", role: .cancel) {}
            }
        }
        .navigationViewStyle(.stack)
    }

    private func previewLine(for profile: GostProfile) -> String {
        switch profile.configFormat {
        case .cli:
            let svc = profile.servicesSpec.split(separator: "\n").first.map(String.init) ?? "(no -L service)"
            return svc
        case .yaml:
            return "YAML · \(profile.yamlConfig.split(separator: "\n").count) lines"
        }
    }
}
