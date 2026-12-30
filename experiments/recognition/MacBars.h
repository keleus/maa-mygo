#pragma once

#include "MacModels.h"
#include "Vision/Battle/BattlefieldDetector.h"

#include <algorithm>
#include <cmath>

namespace mygo
{
// Test the neighbourhood of the 0.30 score threshold on both sides. Nearby
// proposals fully suppressed by a stronger box cannot change the result.
// Use the pinned detector's coordinates and NMS. The original detector
// still applies its own 0.30 threshold and NMS to the selected tensor.
inline bool acceptBars(std::span<const float> output, double x_scale, double y_scale)
{
    constexpr size_t count = 8400;
    constexpr float threshold = 0.30f;
    constexpr float margin = 0.02f;
    const auto scores = output.last(count);
    if (std::ranges::none_of(scores, [](float s) { return std::abs(s - threshold) <= margin; })) {
        return true;
    }

    using Box = asst::BattlefieldDetector::OperatorResult;
    std::vector<Box> boxes;
    for (size_t i = 0; i < count; ++i) {
        if (scores[i] < threshold - margin) {
            continue;
        }
        const int x = static_cast<int>(output[i] / x_scale);
        const int y = static_cast<int>(output[count + i] / y_scale);
        const int w = static_cast<int>(output[2 * count + i] / x_scale);
        const int h = static_cast<int>(output[3 * count + i] / y_scale);
        boxes.push_back({ Box::Cls::Operator, { x - w / 2, y - h / 2, w, h }, scores[i] });
    }
    const auto visible = asst::NMS(std::move(boxes));
    return std::ranges::none_of(visible, [](const Box& box) { return box.score <= threshold + margin; }) ||
           !requestReview(Bars);
}
}
