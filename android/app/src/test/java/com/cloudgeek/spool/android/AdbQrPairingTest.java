package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import java.util.function.IntConsumer;
import org.junit.Test;

public class AdbQrPairingTest {
    private static final class Host implements AdbQrPairing.Host {
        final AdbQrPairing qr = new AdbQrPairing(this);
        final List<String> dismissed = new ArrayList<>();
        Consumer<AdbQrPairing.Ticket> created;
        IntConsumer found;
        Runnable timeout;
        long now = 1_000_000_000_000L, delay;
        String service, pairedId;
        int paired, cancelled;
        boolean waiting;
        public Runnable create(Consumer<AdbQrPairing.Ticket> result) { created = result; return () -> cancelled++; }
        public void dismiss(AdbQrPairing.Ticket ticket) { dismissed.add(ticket.id); }
        public void discover(String service, long timeout, IntConsumer found) { this.service = service; this.found = found; }
        public void cancelDiscovery() { found = null; }
        public void later(Runnable task, long millis) { timeout = task; delay = millis; }
        public void cancel(Runnable task) { timeout = null; }
        public long now() { return now; }
        public void waiting(boolean value) { waiting = value; }
        public void pair(AdbQrPairing.Ticket ticket, int port) { pairedId = ticket.id; paired = port; }
        void ticket() { created.accept(new AdbQrPairing.Ticket("ticket", "spool-service", 27000)); }
    }

    @Test public void matchingServiceUsesTheInvitationWithoutDismissingItFirst() {
        Host h = new Host(); h.qr.start(); h.ticket();
        assertTrue(h.waiting); assertEquals(27000, h.delay); assertEquals("spool-service", h.service);
        h.found.accept(44001);
        assertEquals(44001, h.paired); assertEquals("ticket", h.pairedId);
        assertTrue(h.dismissed.isEmpty());
        assertFalse(h.waiting); assertNull(h.timeout); assertNull(h.found);
    }

    @Test public void aLateServiceCannotPairEvenBeforeTheTimerRuns() {
        Host h = new Host(); h.qr.start(); h.now += 5000; h.ticket();
        assertEquals(25000, h.delay);
        h.now += 25000;
        h.found.accept(44001);
        assertEquals(List.of("ticket"), h.dismissed); assertFalse(h.waiting); assertEquals(0, h.paired);
    }

    @Test public void timeoutOrStopDismissAndIgnoreLateServices() {
        for (boolean expire : new boolean[]{true, false}) {
            Host h = new Host(); h.qr.start(); h.ticket(); IntConsumer late = h.found;
            if (expire) h.timeout.run(); else h.qr.stop();
            assertEquals(List.of("ticket"), h.dismissed); assertFalse(h.waiting);
            late.accept(44001); assertEquals(0, h.paired);
        }
    }

    @Test public void restartingCancelsCreationAndOnlyDismissesTheLateInvitation() {
        Host h = new Host(); h.qr.start(); Consumer<AdbQrPairing.Ticket> first = h.created;
        h.qr.start(); h.ticket();
        first.accept(new AdbQrPairing.Ticket("old", "old-service", 27000));
        assertEquals(1, h.cancelled);
        assertEquals(List.of("old"), h.dismissed); assertTrue(h.waiting);
        h.found.accept(44001);
        assertEquals("ticket", h.pairedId);
    }
}
