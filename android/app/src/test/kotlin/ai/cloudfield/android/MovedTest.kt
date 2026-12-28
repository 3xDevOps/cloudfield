package ai.cloudfield.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MovedTest {
    @Test
    fun theOldAppAsksForTheNewOneUntilItIsInstalled() {
        assertEquals(Move.DOWNLOAD, moveFor("ai.cloudfield.android", newInstalled = false))
        assertEquals(Move.REMOVE, moveFor("ai.cloudfield.android", newInstalled = true))
    }

    @Test
    fun theNewAppNeverShowsTheBanner() {
        for (installed in listOf(true, false)) {
            assertEquals(Move.NONE, moveFor("ai.cloudfield.android", installed))
        }
    }

    @Test
    fun closingTheBannerHidesItUntilTheNewAppIsInstalled() {
        assertEquals(Move.NONE, shownMove(Move.DOWNLOAD, dismissed = Move.DOWNLOAD, hasDownload = true))
        assertEquals(Move.REMOVE, shownMove(Move.REMOVE, dismissed = Move.DOWNLOAD, hasDownload = true))
        assertEquals(Move.NONE, shownMove(Move.REMOVE, dismissed = Move.REMOVE, hasDownload = true))
        assertEquals(Move.DOWNLOAD, shownMove(Move.DOWNLOAD, dismissed = null, hasDownload = true))
    }

    @Test
    fun aBuildWithNoFileOffersNoDownload() {
        assertEquals(Move.NONE, shownMove(Move.DOWNLOAD, dismissed = null, hasDownload = false))
        assertEquals(Move.REMOVE, shownMove(Move.REMOVE, dismissed = null, hasDownload = false))
    }

    @Test
    fun theBannerStepsAsideWhileTheKeyboardIsOpen() {
        for (move in listOf(Move.DOWNLOAD, Move.REMOVE)) {
            assertFalse(bannerVisible(move, keyboardOpen = true))
            assertTrue(bannerVisible(move, keyboardOpen = false))
        }
        assertFalse(bannerVisible(Move.NONE, keyboardOpen = false))
    }

    @Test
    fun theNewAppIsDownloadedFromTheReleaseOfThisBuild() {
        for (versionName in listOf("0.11.0", "0.11.0-nightly.7", "0.11.0-beta.2")) {
            assertEquals(
                UpdateTarget("https://github.com/3xDevOps/cloudfield/releases/download/v$versionName/cloudfield-android.apk"),
                newAppTarget(versionName),
            )
        }
    }

    @Test
    fun aBuildThatIsNotAReleaseHasNoDownload() {
        for (versionName in listOf("", "dev", "0.11.0/../../evil", "0.11.0?x=1")) {
            assertNull(versionName, newAppTarget(versionName))
        }
    }

    // The old app keeps updating over itself from its own file: a release
    // that carries cloudfield-android.apk must not change what it fetches,
    // because that file is another package and Android refuses it as an update.
    @Test
    fun theOldAppStillUpdatesFromItsOwnFile() {
        assertEquals(
            listOf(UpdateTarget("https://github.com/3xDevOps/cloudfield/releases/download/v0.11.0/cloudfield-android.apk")),
            updateTargets(InstallSource.RELEASE, "ai.cloudfield.android", "v0.11.0"),
        )
        assertNotEquals(updateTargets(InstallSource.RELEASE, "ai.cloudfield.android", "v0.11.0"), listOf(newAppTarget("0.11.0")))
    }
}
