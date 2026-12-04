package io.aether.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Test

class MovedTest {
    @Test
    fun theOldAppAsksForTheNewOneUntilItIsInstalled() {
        assertEquals(Move.DOWNLOAD, moveFor("io.aether.android", newInstalled = false))
        assertEquals(Move.REMOVE, moveFor("io.aether.android", newInstalled = true))
    }

    @Test
    fun theNewAppNeverShowsTheBanner() {
        for (installed in listOf(true, false)) {
            assertEquals(Move.NONE, moveFor("ai.cloudfield.android", installed))
        }
    }

    @Test
    fun theNewAppIsDownloadedFromTheReleaseOfThisBuild() {
        assertEquals(
            UpdateTarget("https://github.com/3xDevOps/cloudfield/releases/download/v0.11.0/cloudfield-android.apk"),
            newAppTarget("v0.11.0"),
        )
    }

    @Test
    fun aBuildThatIsNotAReleaseHasNoDownload() {
        for (tag in listOf("", "dev", "v0.11.0/../../evil", "v0.11.0?x=1")) {
            assertNull(tag, newAppTarget(tag))
        }
    }

    // The old app keeps updating over itself from its own file: a release
    // that carries cloudfield-android.apk must not change what it fetches,
    // because that file is another package and Android refuses it as an update.
    @Test
    fun theOldAppStillUpdatesFromItsOwnFile() {
        assertEquals(
            listOf(UpdateTarget("https://github.com/3xDevOps/cloudfield/releases/download/v0.11.0/aether-android.apk")),
            updateTargets(InstallSource.RELEASE, "io.aether.android", "v0.11.0"),
        )
        assertNotEquals(updateTargets(InstallSource.RELEASE, "io.aether.android", "v0.11.0"), listOf(newAppTarget("v0.11.0")))
    }
}
