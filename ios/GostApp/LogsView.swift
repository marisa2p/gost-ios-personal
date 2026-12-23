import SwiftUI
import UIKit

struct LogsView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    @State private var searchText = ""
    @State private var levelFilter = "all"

    private var filteredLogs: [GostLogEntry] {
        viewModel.logs.filter { entry in
            let levelOK = levelFilter == "all" || entry.level.lowercased() == levelFilter
            let queryOK = searchText.isEmpty
                || entry.message.localizedCaseInsensitiveContains(searchText)
                || entry.level.localizedCaseInsensitiveContains(searchText)
            return levelOK && queryOK
        }
    }

    var body: some View {
        NavigationView {
            VStack(spacing: 0) {
                Picker("Level", selection: $levelFilter) {
                    Text("All").tag("all")
                    Text("Debug").tag("debug")
                    Text("Info").tag("info")
                    Text("Warn").tag("warn")
                    Text("Error").tag("error")
                }
                .pickerStyle(.segmented)
                .padding(.horizontal)
                .padding(.vertical, 8)

                if filteredLogs.isEmpty {
                    Spacer()
                    VStack(spacing: 8) {
                        Image(systemName: "doc.text.magnifyingglass")
                            .font(.largeTitle)
                            .foregroundColor(.secondary)
                        Text("No logs matching filter")
                            .foregroundColor(.secondary)
                    }
                    Spacer()
                } else {
                    List(filteredLogs.reversed()) { entry in
                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 8) {
                                Text(entry.level.uppercased())
                                    .font(.caption2.monospaced().weight(.bold))
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 1)
                                    .background(color(for: entry.level).opacity(0.16))
                                    .foregroundColor(color(for: entry.level))
                                    .cornerRadius(4)
                                Text(entry.timestamp)
                                    .font(.caption2.monospaced())
                                    .foregroundColor(.secondary)
                            }
                            Text(entry.message)
                                .font(.system(.caption, design: .monospaced))
                                .textSelection(.enabled)
                        }
                        .padding(.vertical, 2)
                    }
                    .listStyle(.plain)
                }
            }
            .navigationTitle("Logs")
            .searchable(text: $searchText, prompt: "Filter log messages")
            .toolbar {
                ToolbarItem(placement: .navigationBarLeading) {
                    Button("Clear") {
                        viewModel.clearLogs()
                    }
                    .disabled(viewModel.logs.isEmpty)
                }
                ToolbarItem(placement: .navigationBarTrailing) {
                    Button {
                        let text = filteredLogs
                            .map { "[\($0.timestamp)] [\($0.level.uppercased())] \($0.message)" }
                            .joined(separator: "\n")
                        UIPasteboard.general.string = text
                        viewModel.alertMessage = "Copied \(filteredLogs.count) log line(s) to clipboard."
                    } label: {
                        Image(systemName: "doc.on.clipboard")
                    }
                    .disabled(filteredLogs.isEmpty)
                }
            }
        }
        .navigationViewStyle(.stack)
    }

    private func color(for level: String) -> Color {
        switch level.lowercased() {
        case "error", "fatal": return .red
        case "warn": return .orange
        case "info": return .blue
        case "debug", "trace": return .secondary
        default: return .primary
        }
    }
}
