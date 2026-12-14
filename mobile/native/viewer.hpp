#pragma once

// C++17 ownership adapter for the HarmonyOS NDK and Objective-C++.
// Include the generated OGVViewer.h from the matching architecture.
#include "OGVViewer.h"
#include <cstdint>
#include <memory>
#include <string>

namespace ogv {

// Pass this by value to a presentation callback, never a borrowed frame.
// A stale handle/epoch or repeated notification is rejected by the core.
struct Presentation {
    std::uint64_t handle{};
    std::int64_t epoch{}, pts{};
    bool rendered() const {
        return handle && OGVAcknowledge(handle, epoch, pts, OGV_RENDERED);
    }
};

class Frame final {
    std::uint64_t handle_;
    std::unique_ptr<OGVFrame, decltype(&OGVFreeFrame)> frame_;
    bool pending_;

public:
    explicit Frame(std::uint64_t handle, int format = OGV_ANNEX_B)
        : handle_(handle), frame_(OGVNextFrame(handle, format), OGVFreeFrame),
          pending_(frame_ != nullptr) {}
    Frame(Frame&&) noexcept = default;
    Frame(const Frame&) = delete;
    Frame& operator=(const Frame&) = delete;
    ~Frame() {
        if (frame_ && pending_)
            OGVAcknowledge(handle_, frame_->epoch, frame_->pts_us, OGV_REJECT);
    }

    explicit operator bool() const { return bool(frame_); }
    const OGVFrame* operator->() const { return frame_.get(); }

    // Only after the decoder has accepted the compressed data. If it
    // borrows buffers, retain this object until the decoder releases them.
    [[nodiscard]] Presentation submitted() {
        if (!frame_ || !pending_) return {};
        pending_ = false;
        if (!OGVAcknowledge(handle_, frame_->epoch, frame_->pts_us, OGV_SUBMITTED))
            return {};
        return {handle_, frame_->epoch, frame_->pts_us};
    }
};

// One per surface session. Stop polling before destruction.
class Viewer final {
    std::uint64_t handle_;

public:
    Viewer(std::string address, std::string password, std::string name)
        : handle_(address.find(char(0)) != std::string::npos ||
                  password.find(char(0)) != std::string::npos ||
                  name.find(char(0)) != std::string::npos ? 0 :
                  OGVOpenViewer(address.data(), password.data(), name.data())) {}
    Viewer(const Viewer&) = delete;
    Viewer& operator=(const Viewer&) = delete;
    ~Viewer() { if (handle_) OGVCloseViewer(handle_); }
    explicit operator bool() const { return handle_ != 0; }
    Frame next(int format = OGV_ANNEX_B) const { return Frame(handle_, format); }
    std::string status() const {
        std::unique_ptr<char, decltype(&OGVFreeStatus)> p(OGVStatus(handle_), OGVFreeStatus);
        return p ? std::string(p.get()) : std::string();
    }
};
} // namespace ogv
