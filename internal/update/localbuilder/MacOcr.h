#pragma once

// FastDeploy keeps its normal resizing, ordering, DB thresholds and decoder.
#include "MacModels.h"
#include <array>
#include <cmath>
#include <cstring>
#include <mutex>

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
        if (enabled(Detection) && inputs.size() == 1 && inputs[0].device == fd::Device::CPU && inputs[0].dtype == fd::FP32 &&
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
    using Base::Predict;
    static constexpr size_t in = 3 * 48 * 320;
    static constexpr size_t out = 40 * 18710;

    // A new recognizer (including a dictionary or resource reload) starts empty.
    // Cache only raw single-line predictions. Task rules and ROI offsets still
    // run for every request. Never retain a submatrix of the whole screenshot.
    bool Predict(const cv::Mat& image, std::string* text, float* score) override
    {
        if (!enabled(Recognition) || !text || !score || image.empty() || image.dims != 2 ||
            image.type() != CV_8UC3 || image.total() > (64 * 1024) / 3) {
            return Base::Predict(image, text, score);
        }
        std::lock_guard guard(line_lock);
        for (const auto& line : lines) {
            if (line.samePixels(image)) {
                *text = line.text;
                *score = line.score;
                return true;
            }
        }
        if (!Base::Predict(image, text, score)) {
            return false;
        }
        if (!text->empty() && std::isfinite(*score)) {
            lines[next] = { image.clone(), *text, *score };
            next = (next + 1) % lines.size();
        }
        return true;
    }

    bool Infer() override { return Infer(reused_input_tensors_, &reused_output_tensors_); }

    bool Infer(Tensors& inputs, Tensors* outputs) override
    {
        if (!enabled(Recognition) || inputs.size() != 1 || inputs[0].device != fd::Device::CPU || inputs[0].dtype != fd::FP32 ||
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
        *outputs = std::move(result);
        return true;
    }

private:
    struct Line
    {
        cv::Mat pixels;
        std::string text;
        float score = 0;

        bool samePixels(const cv::Mat& image) const
        {
            if (pixels.rows != image.rows || pixels.cols != image.cols) {
                return false;
            }
            for (int row = 0; row < image.rows; ++row) {
                if (std::memcmp(pixels.ptr(row), image.ptr(row), image.cols * image.elemSize()) != 0) {
                    return false;
                }
            }
            return true;
        }
    };
    std::mutex line_lock;
    std::array<Line, 32> lines;
    size_t next = 0;
};
} // namespace mygo
