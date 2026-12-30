#pragma once

// FastDeploy keeps its normal resizing, ordering, DB thresholds and decoder.
// Intercept only the two attested, contiguous CPU tensors before ORT inference.
#include "MacModels.h"

#include <cstdlib>
#include <cstring>

namespace mygo
{
namespace fd = fastdeploy;
using Tensors = std::vector<fd::FDTensor>;

struct Detector final : fd::vision::ocr::DBDetector
{
    using DBDetector::DBDetector;

    bool Infer() override { return Infer(reused_input_tensors_, &reused_output_tensors_); }

    bool Infer(Tensors& inputs, Tensors* outputs) override
    {
        if (inputs.size() == 1 && inputs[0].device == fd::Device::CPU && inputs[0].dtype == fd::FP32 &&
            inputs[0].shape == std::vector<int64_t> { 1, 3, 544, 960 }) {
            Tensors result(1);
            result[0].Allocate(fd::FP32, { 1, 1, 544, 960 });
            if (predict(Detection, { static_cast<float*>(inputs[0].GetData()), 3 * 544 * 960 },
                        { static_cast<float*>(result[0].GetData()), 544 * 960 })) {
                *outputs = std::move(result);
                return true;
            }
        }
        return DBDetector::Infer(inputs, outputs);
    }
};

struct Recognizer final : fd::vision::ocr::Recognizer
{
    using Base = fd::vision::ocr::Recognizer;
    using Base::Base;
    static constexpr size_t in = 3 * 48 * 320;
    static constexpr size_t out = 40 * 18710;

    bool Infer() override { return Infer(reused_input_tensors_, &reused_output_tensors_); }

    bool Infer(Tensors& inputs, Tensors* outputs) override
    {
        if (inputs.size() != 1 || inputs[0].device != fd::Device::CPU || inputs[0].dtype != fd::FP32 ||
            inputs[0].shape.size() != 4) {
            return Base::Infer(inputs, outputs);
        }
        const int64_t n = inputs[0].shape[0];
        if (n < 1 || n > 6 || inputs[0].shape != std::vector<int64_t> { n, 3, 48, 320 }) {
            return Base::Infer(inputs, outputs);
        }
        Tensors result(1);
        result[0].Allocate(fd::FP32, { n, 40, 18710 });
        auto src = static_cast<float*>(inputs[0].GetData());
        auto dst = static_cast<float*>(result[0].GetData());
        for (int64_t i = 0; i < n; ++i) {
            if (!predict(Recognition, { src + i * in, in }, { dst + i * out, out })) {
                return Base::Infer(inputs, outputs);
            }
        }

        // Rescore uncertain lines with the unmodified FP32 model, preserving
        // the preprocessed pixels and original positions inside the batch.
        if (std::getenv("MYGO_ML_REVIEW") && !review(inputs[0], result)) {
            return Base::Infer(inputs, outputs);
        }
        *outputs = std::move(result);
        return true;
    }

    bool review(fd::FDTensor& input, Tensors& result)
    {
        std::vector<std::string> texts;
        std::vector<float> scores;
        if (!GetPostprocessor().Run(result, &texts, &scores) || scores.size() != size_t(input.shape[0])) {
            return false;
        }
        std::vector<size_t> rows;
        for (size_t i = 0; i < scores.size(); ++i) {
            if (!(scores[i] >= 0.95f)) {
                rows.push_back(i);
            }
        }
        if (rows.empty()) {
            return true;
        }

        const auto count = static_cast<int64_t>(rows.size());
        Tensors check(1), verified;
        check[0].Allocate({ count, 3, 48, 320 }, fd::FP32, input.name);
        for (size_t i = 0; i < rows.size(); ++i) {
            std::memcpy(static_cast<float*>(check[0].GetData()) + i * in,
                        static_cast<float*>(input.GetData()) + rows[i] * in, in * sizeof(float));
        }
        if (!Base::Infer(check, &verified) || verified.size() != 1 || verified[0].dtype != fd::FP32 ||
            verified[0].shape != std::vector<int64_t> { count, 40, 18710 }) {
            return false;
        }
        for (size_t i = 0; i < rows.size(); ++i) {
            std::memcpy(static_cast<float*>(result[0].GetData()) + rows[i] * out,
                        static_cast<float*>(verified[0].GetData()) + i * out, out * sizeof(float));
        }
        return true;
    }
};
}
