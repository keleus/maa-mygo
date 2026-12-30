#pragma once

#include <cstdint>
#include <span>

namespace mygo
{
enum Model : int { Skill, Direction, Bars, Detection, Recognition, Count };

// One configuration per isolated process. A miss always leaves the original
// MaaCore inference path available. Output is valid only on success.
bool enabled(Model model);
bool requestReview(Model model);
bool predict(Model model, std::span<const float> input, std::span<float> output);
}
