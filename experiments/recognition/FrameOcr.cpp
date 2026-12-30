// Built only into the isolated experimental MaaCore (one handle per worker).
// No result or frame cache. The owner must keep the queue idle throughout
// this synchronous call and must not reload resources concurrently.
#include <cmath>
#include <mutex>
#include "AsstCaller.h"
#include "Common/AsstMsg.h"
#include "Config/ResourceLoader.h"
#include "MaaUtils/NoWarningCV.hpp"
#include "Vision/OCRer.h"

extern "C" AsstBool ASSTAPI MaaMyGOFrameOcrV1(
    AsstHandle handle,
    const uint8_t* data,
    AsstSize size,
    const char* options,
    AsstApiCallback callback,
    void* cookie)
{
    try {
        static std::mutex busy;
        std::unique_lock guard(busy, std::try_to_lock);
        if (!guard || !handle || !data || !options || !callback || !asst::ResourceLoader::get_instance().loaded() ||
            AsstRunning(handle)) {
            return 0;
        }
        const auto request = json::parse(options);
        if (!request || !request->is_object()) {
            return 0;
        }
        constexpr int width = 1280;
        constexpr int height = 720;
        const auto roi = request->find<asst::Rect>("roi");
        if (!roi || roi->x < 0 || roi->y < 0 || roi->width <= 0 || roi->height <= 0 ||
            roi->width > width || roi->height > height || roi->x > width - roi->width || roi->y > height - roi->height) {
            return 0;
        }

        cv::Mat frame;
        const auto format = request->get("format", "");
        if (format == "bgr" && size == width * height * 3) {
            // OpenCV wraps caller-owned memory. OCRer receives a read-only view.
            frame = cv::Mat(height, width, CV_8UC3, const_cast<uint8_t*>(data));
        }
        else if (format == "rgb" && size == width * height * 3) {
            // The Go dorm scanner already owns an RGB canvas. Preserve it
            // for subsequent rows and for the original full-scan fallback.
            const cv::Mat rgb(height, width, CV_8UC3, const_cast<uint8_t*>(data));
            cv::cvtColor(rgb, frame, cv::COLOR_RGB2BGR);
        }
        else if (format == "png" && size > 0 && size <= 4 * 1024 * 1024) {
            const cv::Mat bytes(1, static_cast<int>(size), CV_8U, const_cast<uint8_t*>(data));
            frame = cv::imdecode(bytes, cv::IMREAD_COLOR);
            if (frame.cols != width || frame.rows != height) {
                return 0;
            }
        }
        else {
            return 0;
        }

        const bool is_char = request->get("use_char_model", false);
        asst::OcrPack& pack = is_char ? static_cast<asst::OcrPack&>(asst::CharOcr::get_instance())
                                     : asst::WordOcr::get_instance();
        asst::OCRer analyzer(frame, *roi);
        analyzer.set_ocr_pack(&pack);
        analyzer.set_use_char_model(is_char);
        analyzer.set_without_det(request->get("without_det", false));
        asst::OCRer::RawCache raw;
        const auto words = analyzer.analyze(&raw);
        if (raw.entries.empty() || !pack.last_recognize_ok()) {
            return 0;
        }
        for (const auto& entry : raw.entries) {
            for (const auto& word : entry.results) {
                if (!std::isfinite(word.score)) {
                    return 0;
                }
            }
        }
        json::array results;
        if (words) {
            for (const auto& word : *words) {
                results.emplace_back(json::object {
                    { "text", word.text },
                    { "rect", static_cast<json::value>(word.rect) },
                    { "score", word.score },
                });
            }
        }
        const auto& status = pack.runtime_status();
        const json::value event = json::object {
            { "what", "OcrEvalItem" },
            { "details", json::object {
                { "ok", true }, { "id", request->get("id", "frame") }, { "results", std::move(results) },
                { "active_backend", std::string(asst::ocr_runtime_backend_name(status.active_backend)) },
                { "fell_back_to_cpu", status.fell_back_to_cpu },
            } },
        };
        const auto payload = event.dumps();
        callback(static_cast<AsstMsgId>(asst::AsstMsg::SubTaskExtraInfo), payload.c_str(), cookie);
        return 1;
    }
    catch (...) {
        // Never unwind through a foreign callback or into Go.
        return 0;
    }
}
