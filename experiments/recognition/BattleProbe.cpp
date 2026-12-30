// Measurement only. Feed fixed frames to the actual battle analyzers without
// connecting a controller, changing game state or emulating any inputs.
#include <chrono>
#include <cmath>
#include "AsstCaller.h"
#include "MaaUtils/NoWarningCV.hpp"
#include "Vision/Battle/BattlefieldClassifier.h"
#include "Vision/Battle/BattlefieldDetector.h"

extern "C" AsstBool ASSTAPI MaaMyGOBattleProbeV1(
    AsstHandle handle,
    const uint8_t* data,
    AsstSize size,
    int32_t kind,
    int32_t x,
    int32_t y,
    AsstApiCallback callback,
    void* cookie)
{
    try {
        if (!handle || AsstRunning(handle) || !callback || !data || size != 1280 * 720 * 3 || kind < 0 || kind > 2) {
            return 0;
        }
        const cv::Mat frame(720, 1280, CV_8UC3, const_cast<uint8_t*>(data));
        json::array values;
        const auto start = std::chrono::steady_clock::now();
        if (kind == 2) {
            asst::BattlefieldDetector detector(frame);
            detector.set_object_of_interest({ .operators = true });
            const auto result = detector.analyze();
            if (!result) {
                return 0;
            }
            for (const auto& op : result->operators) {
                if (!std::isfinite(op.score)) {
                    return 0;
                }
                values.emplace_back(json::array { op.rect.x, op.rect.y, op.rect.width, op.rect.height, op.score });
            }
        }
        else {
            const int radius = kind == 0 ? 32 : 48;
            if (x < radius || y < radius || x > 1280 - radius || y > 720 - radius) {
                return 0;
            }
            asst::BattlefieldClassifier classifier(frame);
            classifier.set_object_of_interest({ .skill_ready = kind == 0, .deploy_direction = kind == 1 });
            // BattleSkillReady.rectMove = [-28, -140, 64, 64] at the pinned revision.
            classifier.set_base_point(kind == 0 ? asst::Point(x - 4, y + 108) : asst::Point(x, y));
            const auto result = classifier.analyze();
            if (!result) {
                return 0;
            }
            const auto& rect = kind == 0 ? result->skill_ready.rect : result->deploy_direction.rect;
            if (rect.x != x - radius || rect.y != y - radius || rect.width != 2 * radius || rect.height != 2 * radius) {
                return 0;
            }
            auto append = [&](const auto& scores) {
                for (float score : scores) {
                    if (!std::isfinite(score)) {
                        return false;
                    }
                    values.emplace_back(score);
                }
                return true;
            };
            if (!(kind == 0 ? append(result->skill_ready.prob) : append(result->deploy_direction.prob))) {
                return 0;
            }
        }
        const auto us = std::chrono::duration_cast<std::chrono::microseconds>(
            std::chrono::steady_clock::now() - start).count();
        const json::value event = json::object { { "us", us }, { "values", std::move(values) } };
        const auto payload = event.dumps();
        callback(kind, payload.c_str(), cookie);
        return 1;
    }
    catch (...) {
        return 0;
    }
}
