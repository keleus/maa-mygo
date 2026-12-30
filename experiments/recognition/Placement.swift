// Read the plan of the final compiled assets with the same device policies
// as the native worker. This is not a sample of live ANE utilization.
import CoreML
import Foundation

@available(macOS 14.4, *)
func device(_ usage: MLComputePlan.DeviceUsage?) -> String {
    switch usage?.preferred {
    case .cpu: return "CPU"
    case .gpu: return "GPU"
    case .neuralEngine: return "ANE"
    default: return "unknown"
    }
}

if #available(macOS 14.4, *) {
    for path in CommandLine.arguments.dropFirst() {
        let url = URL(fileURLWithPath: path)
        let name = url.deletingPathExtension().lastPathComponent
        let config = MLModelConfiguration()
        config.computeUnits = name.hasSuffix("32") ? .cpuAndGPU : .cpuAndNeuralEngine
        let plan = try await MLComputePlan.load(contentsOf: url, configuration: config)
        var counts: [String: Int] = [:]
        switch plan.modelStructure {
        case .program(let program):
            for f in program.functions.values {
                for op in f.block.operations where op.operatorName != "const" {
                    counts[device(plan.deviceUsage(for: op)), default: 0] += 1
                }
            }
        case .neuralNetwork(let network):
            for layer in network.layers {
                counts[device(plan.deviceUsage(for: layer)), default: 0] += 1
            }
        default: fatalError("Unrecognized Core ML graph")
        }
        print("\(name) preferred devices \(counts)")
    }
} else {
    print("MLComputePlan unavailable before macOS 14.4")
}
