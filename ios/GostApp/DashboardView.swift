import SwiftUI

struct DashboardView: View {
    @EnvironmentObject private var viewModel: AppViewModel

    private let memoryBudgetBytes: Double = 50 * 1024 * 1024

    var body: some View {
        NavigationView {
            ScrollView {
                VStack(spacing: 20) {
                    statusCard
                    if let profile = viewModel.activeProfile {
                        activeProfileCard(profile)
                    }
                    statsGrid
                    memoryCard
                    if !viewModel.activeServices.isEmpty {
                        servicesCard
                    }
                }
                .padding()
            }
            .background(Color(.systemGroupedBackground))
            .navigationTitle("GOST \(GostConstants.gostVersion)")
        }
        .navigationViewStyle(.stack)
    }

    private var statusCard: some View {
        VStack(spacing: 16) {
            Button(action: { viewModel.toggleConnection() }) {
                ZStack {
                    Circle()
                        .fill(statusColor.opacity(0.15))
                        .frame(width: 132, height: 132)
                    Circle()
                        .stroke(statusColor, lineWidth: 4)
                        .frame(width: 112, height: 112)
                    Image(systemName: viewModel.isTransitioning ? "hourglass" : "power")
                        .font(.system(size: 42, weight: .semibold))
                        .foregroundColor(statusColor)
                }
            }
            .buttonStyle(.plain)
            .disabled(viewModel.isTransitioning)

            VStack(spacing: 4) {
                Text(viewModel.statusTitle)
                    .font(.title3.weight(.semibold))
                    .foregroundColor(statusColor)
                Text(viewModel.isActive ? "Uptime \(GostFormatters.uptime(viewModel.stats.uptimeSeconds))" : "Tap to start tunnel or local proxy")
                    .font(.subheadline)
                    .foregroundColor(.secondary)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 24)
        .background(Color(.secondarySystemGroupedBackground))
        .cornerRadius(16)
    }

    private func activeProfileCard(_ profile: GostProfile) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("Active Profile")
                    .font(.caption.weight(.semibold))
                    .foregroundColor(.secondary)
                Spacer()
                Text(profile.mode.shortBadge)
                    .font(.caption2.weight(.bold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(Color.accentColor.opacity(0.15))
                    .foregroundColor(.accentColor)
                    .cornerRadius(6)
            }

            Menu {
                ForEach(viewModel.profiles) { candidate in
                    Button {
                        viewModel.selectProfile(candidate)
                    } label: {
                        if candidate.id == profile.id {
                            Label(candidate.name, systemImage: "checkmark")
                        } else {
                            Text(candidate.name)
                        }
                    }
                }
            } label: {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(profile.name)
                            .font(.headline)
                            .foregroundColor(.primary)
                        Text("\(profile.mode.title) · \(profile.configFormat.title)")
                            .font(.caption)
                            .foregroundColor(.secondary)
                    }
                    Spacer()
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.caption)
                        .foregroundColor(.secondary)
                }
            }
            .disabled(viewModel.isActive || viewModel.isTransitioning)
        }
        .padding()
        .background(Color(.secondarySystemGroupedBackground))
        .cornerRadius(16)
    }

    private var statsGrid: some View {
        LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], spacing: 12) {
            metricTile(title: "Download", value: GostFormatters.byteCount(viewModel.stats.bytesOut), icon: "arrow.down.circle.fill", tint: .green)
            metricTile(title: "Upload", value: GostFormatters.byteCount(viewModel.stats.bytesIn), icon: "arrow.up.circle.fill", tint: .blue)
            metricTile(title: "Requests", value: "\(viewModel.stats.requestsTotal)", icon: "arrow.left.arrow.right.circle.fill", tint: .indigo)
            metricTile(title: "Active / Errors", value: "\(viewModel.stats.requestsInFlight) / \(viewModel.stats.handlerErrors + viewModel.stats.chainErrors)", icon: "exclamationmark.triangle.fill", tint: (viewModel.stats.handlerErrors + viewModel.stats.chainErrors) > 0 ? .orange : .secondary)
        }
    }

    private func metricTile(title: String, value: String, icon: String, tint: Color) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: icon)
                    .foregroundColor(tint)
                Text(title)
                    .font(.caption)
                    .foregroundColor(.secondary)
            }
            Text(value)
                .font(.headline.monospacedDigit())
                .lineLimit(1)
                .minimumScaleFactor(0.75)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding()
        .background(Color(.secondarySystemGroupedBackground))
        .cornerRadius(14)
    }

    private var memoryCard: some View {
        let sys = Double(viewModel.stats.sysBytes)
        let ratio = min(max(sys / memoryBudgetBytes, 0), 1)
        let barColor: Color = ratio > 0.8 ? .red : (ratio > 0.6 ? .orange : .accentColor)

        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Label("Go Runtime Memory", systemImage: "memorychip")
                    .font(.subheadline.weight(.semibold))
                Spacer()
                Text("\(GostFormatters.byteCount(viewModel.stats.sysBytes)) / 50 MiB NE cap")
                    .font(.caption.monospacedDigit())
                    .foregroundColor(.secondary)
            }
            ProgressView(value: ratio)
                .tint(barColor)
            Text("Heap: \(GostFormatters.byteCount(viewModel.stats.heapAllocBytes)) · Goroutines: \(viewModel.stats.goroutines) · Soft limit: \(viewModel.memoryLimitMB) MiB")
                .font(.caption)
                .foregroundColor(.secondary)
        }
        .padding()
        .background(Color(.secondarySystemGroupedBackground))
        .cornerRadius(16)
    }

    private var servicesCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("Active Services")
                .font(.subheadline.weight(.semibold))
            ForEach(viewModel.activeServices) { svc in
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(svc.name.isEmpty ? svc.handler : svc.name)
                            .font(.subheadline.weight(.medium))
                        Text(svc.addr)
                            .font(.caption.monospaced())
                            .foregroundColor(.secondary)
                    }
                    Spacer()
                    Text("\(svc.handler)+\(svc.listener)")
                        .font(.caption2.monospaced().weight(.semibold))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Color(.tertiarySystemFill))
                        .cornerRadius(6)
                }
                if svc.id != viewModel.activeServices.last?.id {
                    Divider()
                }
            }
        }
        .padding()
        .background(Color(.secondarySystemGroupedBackground))
        .cornerRadius(16)
    }

    private var statusColor: Color {
        if viewModel.isActive { return .green }
        if viewModel.isTransitioning { return .orange }
        return .secondary
    }
}
