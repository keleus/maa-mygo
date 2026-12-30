// Experimental arm64 MaaCore only. Keep Core ML and the existing ONNX
// runtime in one process without loading a second copy of ONNX Runtime.
#import <CoreML/CoreML.h>

#include "MacModels.h"
#include "AsstCaller.h"

#include <algorithm>
#include <array>
#include <atomic>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <mutex>
#include <string_view>

namespace
{
struct Spec
{
    const char* name;
    int h;
    int w;
    int output_count;
};
constexpr Spec specs[] = {
    { "skill", 64, 64, 3 },
    { "direction", 96, 96, 4 },
    { "bars", 640, 640, 5 * 8400 },
    { "det", 544, 960, 544 * 960 },
    { "rec", 48, 320, 40 * 18710 },
};
static_assert(std::size(specs) == mygo::Count);

struct Slot
{
    std::mutex lock;
    MLModel* model = nil;
    bool failed = false;
    std::atomic<uint64_t> hits = 0;
    std::atomic<uint64_t> failures = 0;
    std::atomic<uint64_t> reviews = 0;
};
std::array<Slot, mygo::Count> slots;

std::string_view option(const char* key)
{
    const char* value = std::getenv(key);
    return value ? value : "";
}

MLModel* load(mygo::Model kind)
{
    const auto& spec = specs[kind];
    const auto folder = option("MYGO_ML_DIR").empty() ? std::filesystem::path(option("MAA_MAC_HOME")) / "apple"
                                                       : std::filesystem::path(option("MYGO_ML_DIR"));
    if (!std::filesystem::is_regular_file(folder.parent_path() / ".maamac-test")) {
        return nil;
    }
    const bool fp32 = option("MYGO_ML_UNITS") == "mixed" &&
                      (kind == mygo::Detection || kind == mygo::Recognition);
    const auto path = folder / (std::string(spec.name) + (fp32 ? "32.mlmodelc" : ".mlmodelc"));
    MLModelConfiguration* config = [MLModelConfiguration new];
    config.computeUnits = option("MYGO_ML_UNITS") == "cpu" ? MLComputeUnitsCPUOnly : MLComputeUnitsCPUAndNeuralEngine;
    if (fp32) {
        config.computeUnits = MLComputeUnitsCPUAndGPU;
    }
    NSError* error = nil;
    NSURL* url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path.c_str()]];
    MLModel* model = [MLModel modelWithContentsOfURL:url configuration:config error:&error];
    if (!model || model.modelDescription.inputDescriptionsByName.count != 1 ||
        model.modelDescription.outputDescriptionsByName.count != 1) {
        fprintf(stderr, "%s Core ML load failed: %s\n", spec.name, error ? error.localizedDescription.UTF8String : "bad I/O");
        return nil;
    }
    return model;
}

NSArray<NSNumber*>* outputShape(mygo::Model model)
{
    switch (model) {
    case mygo::Skill: return @[ @1, @3 ];
    case mygo::Direction: return @[ @1, @4 ];
    case mygo::Bars: return @[ @1, @5, @8400 ];
    case mygo::Detection: return @[ @1, @1, @544, @960 ];
    case mygo::Recognition: return @[ @1, @40, @18710 ];
    default: return nil;
    }
}

bool run(MLModel* model, mygo::Model kind, std::span<const float> input, std::span<float> output)
{
    const auto& spec = specs[kind];
    NSString* key = model.modelDescription.inputDescriptionsByName.allKeys.firstObject;
    NSString* outKey = model.modelDescription.outputDescriptionsByName.allKeys.firstObject;
    const int hw = spec.h * spec.w;
    NSError* error = nil;
    // Synchronous prediction. The caller owns this contiguous NCHW tensor.
    MLMultiArray* tensor = [[MLMultiArray alloc] initWithDataPointer:const_cast<float*>(input.data())
        shape:@[ @1, @3, @(spec.h), @(spec.w) ] dataType:MLMultiArrayDataTypeFloat32
        strides:@[ @(3 * hw), @(hw), @(spec.w), @1 ] deallocator:nil error:&error];
    if (!tensor) {
        return false;
    }
    MLDictionaryFeatureProvider* features = [[MLDictionaryFeatureProvider alloc]
        initWithDictionary:@{ key: [MLFeatureValue featureValueWithMultiArray:tensor] } error:&error];
    if (!features) {
        return false;
    }
    id<MLFeatureProvider> prediction = [model predictionFromFeatures:features error:&error];
    MLMultiArray* result = [prediction featureValueForName:outKey].multiArrayValue;
    if (!result || result.dataType != MLMultiArrayDataTypeFloat32 || result.count != spec.output_count ||
        ![result.shape isEqualToArray:outputShape(kind)] || result.strides.count != result.shape.count) {
        fprintf(stderr, "%s Core ML inference failed: %s\n", spec.name,
                error ? error.localizedDescription.UTF8String : "unexpected output");
        return false;
    }
    // Core ML may align the 18,710-class recognition rows. Preserve the
    // logical tensor order when copying them to FastDeploy's packed buffer.
    const NSInteger width = result.shape.lastObject.integerValue;
    const NSInteger rows = result.count / width;
    const NSInteger pitch = rows == 1 ? width : result.strides[result.shape.count - 2].integerValue;
    if (result.strides.lastObject.integerValue != 1 || pitch < width) {
        return false;
    }
    NSInteger stride = pitch;
    for (NSInteger i = static_cast<NSInteger>(result.shape.count) - 2; i >= 0; --i) {
        NSInteger dim = result.shape[i].integerValue;
        if (dim > 1 && result.strides[i].integerValue != stride) {
            return false;
        }
        stride *= dim;
    }
    __block bool copied = false;
    [result getBytesWithHandler:^(const void* bytes, NSInteger size) {
        if (bytes && size / static_cast<NSInteger>(sizeof(float)) >= (rows - 1) * pitch + width) {
            for (NSInteger i = 0; i < rows; ++i) {
                std::memcpy(output.data() + i * width, static_cast<const float*>(bytes) + i * pitch, width * sizeof(float));
            }
            copied = true;
        }
    }];
    if (!copied || !std::ranges::all_of(output, [](float x) { return std::isfinite(x); })) {
        fprintf(stderr, "Core ML %s invalid tensor (%ld x %ld, pitch %ld, copied %d)\n",
                spec.name, rows, width, pitch, copied);
        return false;
    }
    return true;
}

// Tiny numerical differences can change the winning class. Retain the
// original ONNX decision for close scores, including ties between negatives.
bool closeSkillScores(std::span<const float> logits)
{
    std::array<float, 3> sorted;
    std::copy(logits.begin(), logits.end(), sorted.begin());
    std::ranges::sort(sorted);
    const float runner_up = std::exp(sorted[1] - sorted[2]);
    const float sum = 1.f + runner_up + std::exp(sorted[0] - sorted[2]);
    return (1.f - runner_up) / sum < 0.05f;
}
}

bool mygo::enabled(Model model)
{
    static const bool isolated = option("MAA_MAC_TEST") == "1" && !option("MAA_MAC_HOME").empty() &&
        std::filesystem::is_regular_file(std::filesystem::path(option("MAA_MAC_HOME")) / ".maamac-test");
    const auto mask = option("MYGO_ML_MODELS");
    return isolated && mask.size() == Count && mask[model] == '1';
}

bool mygo::requestReview(Model model)
{
    if (option("MYGO_ML_UNGUARDED") == "1") {
        return false;
    }
    ++slots[model].reviews;
    return true;
}

bool mygo::predict(Model model, std::span<const float> input, std::span<float> output)
{
    const Spec& spec = specs[model];
    if (!enabled(model) || input.size() != size_t(3 * spec.h * spec.w) || output.size() != size_t(spec.output_count)) {
        return false;
    }
    auto& slot = slots[model];
    std::lock_guard guard(slot.lock);
    if (slot.failed) {
        return false;
    }
    @autoreleasepool {
        @try {
            if (!slot.model) {
                slot.model = load(model);
            }
            if (slot.model && run(slot.model, model, input, output)) {
                if (model == Direction) {
                    // Restore the original model's final LogSoftmax(axis=1).
                    const float peak = *std::max_element(output.begin(), output.end());
                    float total = 0;
                    for (float value : output) {
                        total += std::exp(value - peak);
                    }
                    for (float& value : output) {
                        value -= peak + std::log(total);
                    }
                }
                ++slot.hits;
                return model != Skill || !closeSkillScores(output) || !requestReview(model);
            }
        }
        @catch (NSException* exception) {
            fprintf(stderr, "%s Core ML exception: %s\n", spec.name, exception.name.UTF8String);
        }
        ++slot.failures;
        slot.failed = true;
        return false;
    }
}

// A fast benchmark is meaningless if the intended backend never ran.
extern "C" uint64_t ASSTAPI MaaMyGOModelCountV1(int32_t model, int32_t counter)
{
    if (model < 0 || model >= mygo::Count) {
        return 0;
    }
    switch (counter) {
    case 0: return slots[model].hits.load();
    case 1: return slots[model].failures.load();
    case 2: return slots[model].reviews.load();
    default: return 0;
    }
}
