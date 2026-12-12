package org.musiccore.android

import org.junit.Assert.*
import org.junit.Test

class PlaybackAutoVolumeTest {
    @Test fun currentTrackKeepsItsOriginalOrFixedDecisionAcrossPreferenceChanges() {
        val gate = TrackLevelGate()
        assertEquals(TrackLevelDecision.Original, gate.select("current", false))
        assertEquals(TrackLevelDecision.Original, gate.select("current", true))
        assertFalse(gate.isBlocked())
        assertEquals(TrackLevelDecision.Pending, gate.select("next", true))
        assertTrue(gate.isBlocked())
        assertTrue(gate.accept("next", 0.42))
        assertEquals(TrackLevelDecision.Fixed(0.42), gate.select("next", false))
        assertFalse(gate.permitsPreparedNext(false))
        assertFalse(gate.accept("next", 0.9))
        assertEquals(TrackLevelDecision.Fixed(0.42), gate.select("next", true))
        assertEquals(TrackLevelDecision.Original, gate.select("later", false))
        assertTrue(gate.permitsPreparedNext(false))
        assertFalse(gate.permitsPreparedNext(true))
    }

    @Test fun aLateResponseNeverEnablesAReplacementOccurrence() {
        val gate = TrackLevelGate()
        gate.select("generation1:entry", true)
        gate.select("generation2:entry", true)
        assertFalse(gate.accept("generation1:entry", 0.2))
        assertTrue(gate.isBlocked())
        assertTrue(gate.accept("generation2:entry", 1))
        assertEquals(TrackLevelDecision.Fixed(1.0), gate.decision)
    }

    @Test fun malformedMissingOrAmplifyingMeasurementsKeepAudioGated() {
        for (bad in arrayOf(null, "0.5", -0.1, 1.0001, Double.NaN, Double.POSITIVE_INFINITY)) {
            val gate = TrackLevelGate()
            assertEquals(TrackLevelDecision.Pending, gate.select("entry", true))
            assertTrue(gate.accept("entry", bad))
            assertEquals(TrackLevelDecision.Unavailable, gate.decision)
            assertTrue(gate.isBlocked())
            gate.cancelPending()
            assertEquals(TrackLevelDecision.Original, gate.select("entry", false))
        }
    }
}
