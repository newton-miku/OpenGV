// No platform SDK needed: exercise ownership against a fake decoder.
#include "viewer.hpp"
#include <cassert>
#include <utility>

static int released, rejected, queued, shown, closed;
extern "C" {
uint64_t OGVOpenViewer(char*, char*, char*) { return 7; }
void OGVCloseViewer(uint64_t h) { assert(h == 7); ++closed; }
char* OGVStatus(uint64_t) { return nullptr; }
void OGVFreeStatus(char*) {}
OGVFrame* OGVNextFrame(uint64_t h, int format) {
    if (h != 7 || format != OGV_ANNEX_B) return nullptr;
    auto p = new OGVFrame{};
    p->epoch = 3;
    p->pts_us = 17;
    return p;
}
void OGVFreeFrame(OGVFrame* p) { delete p; ++released; }
int OGVAcknowledge(uint64_t h, int64_t epoch, int64_t pts, int event) {
    assert(h == 7 && epoch == 3 && pts == 17);
    if (closed) return 0;
    if (event == OGV_REJECT) ++rejected;
    if (event == OGV_SUBMITTED) ++queued;
    if (event == OGV_RENDERED) ++shown;
    return 1;
}
}

int main() {
    ogv::Presentation ticket;
    {
        ogv::Viewer v("example", "fixture", "tablet");
        assert(v && v.status().empty());
        assert(!v.next(-1));
        { auto pending = v.next(); auto moved = std::move(pending); assert(moved); }
        assert(rejected == 1 && released == 1);
        {
            auto f = v.next();
            ticket = f.submitted();
            assert(!f.submitted().handle);
        }
        assert(queued == 1 && released == 2 && rejected == 1 && shown == 0);
        assert(ticket.rendered() && shown == 1);
    }
    assert(closed == 1 && !ticket.rendered());
}
