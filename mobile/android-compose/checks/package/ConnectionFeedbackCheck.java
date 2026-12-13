import com.opengv.controller.session.ConnectionFeedback;
import com.opengv.controller.session.PresentationLedger;
import com.opengv.controller.session.Recovery;

// JDK source-file mode against the production Kotlin bytecode, never a real connection.
class ConnectionFeedbackCheck {
    static void require(boolean condition, String message) { if (!condition) throw new AssertionError(message); }
    public static void main(String[] args) {
        for (String r : new String[]{"auth","denied","network","timeout","revoked","changed",""})
            require(ConnectionFeedback.recovery(true,r) == Recovery.RETURN_TO_DEVICES, "directory cannot replay ticket: " + r);
        require(ConnectionFeedback.recovery(false,"auth") == Recovery.UPDATE_CODE, "new LAN code");
        require(ConnectionFeedback.recovery(false,"refused") == Recovery.CLOSE, "no retry after refusal");
        require(ConnectionFeedback.recovery(false,"network") == Recovery.RETRY, "explicit network retry");
        require(ConnectionFeedback.recovery(false,"timeout") == Recovery.RETRY, "explicit timeout retry");
        require(ConnectionFeedback.validLocalCode("中".repeat(21)) && !ConnectionFeedback.validLocalCode("中".repeat(22)), "UTF8 wire limit");
        require(!ConnectionFeedback.validLocalCode("") && !ConnectionFeedback.validLocalCode("1\n2"), "reject empty/control");
        int[] calls = {0};
        PresentationLedger ledger = new PresentationLedger(2);
        ledger.queued(1L, () -> { calls[0]++; return true; });
        ledger.queued(2L, () -> { calls[0]++; return true; });
        ledger.queued(3L, () -> { calls[0]++; return true; });
        require(!ledger.confirm(1L) && !ledger.confirm(4L) && calls[0]==0, "unknown or evicted PTS");
        require(ledger.confirm(3L) && calls[0]==1, "only matching frame confirms");
        require(!ledger.confirm(3L) && !ledger.confirm(2L) && calls[0]==1, "no replay or old frame");
        ledger.queued(4L, () -> false);
        require(!ledger.confirm(4L), "native rejection must stay closed");
        ledger.queued(5L, () -> { calls[0]++; return true; });
        ledger.clear();
        require(!ledger.confirm(5L) && calls[0]==1, "no stale decoder receipt");
        System.out.println("PASS: directory/LAN recovery, UTF-8 code limits, exact frame receipt, stale decoder");
    }
}
