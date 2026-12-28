package ai.cloudfield.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val BASE = "https://my-server.ts.net/"
private const val SERVER = "abcdefghijklmnopqrstuvwxyz"
private const val INVITATION = "inv-7k2m9q4xbd"
private const val SECRET = "abcdefghijk23456"
private const val JOIN =
    "cloudfield://join?edge=https://edge.example.test&server=$SERVER&invitation=$INVITATION#$SECRET"
private const val CLAIM = "cloudfield://claim?edge=https://edge.example.test&server=$SERVER#$SECRET"

class DeepLinkTest {
    @Test
    fun runLinkOpensThatRunOnTheDashboard() {
        assertEquals("$BASE?run=01k4x7m2qc", deepLinkUrl(BASE, "cloudfield://run/01k4x7m2qc"))
        assertEquals("$BASE?run=run-7k2m9q4xbd", deepLinkUrl(BASE, "cloudfield://run/run-7k2m9q4xbd"))
    }

    @Test
    fun schemeCaseIsAcceptedBecauseAndroidLowercasesItAnyway() {
        assertEquals("$BASE?run=01k4x7m2qc", deepLinkUrl(BASE, "CLOUDFIELD://run/01k4x7m2qc"))
    }

    @Test
    fun otherSchemesAndHostsAreNotRunLinks() {
        assertNull(deepLinkUrl(BASE, "https://my-server.ts.net/"))
        assertNull(deepLinkUrl(BASE, "cloudfield://workspace/01k4x7m2qc"))
        assertNull(deepLinkUrl(BASE, "not a url"))
    }

    @Test
    fun anIdThatIsNotARunIdIsRefused() {
        assertNull(deepLinkUrl(BASE, "cloudfield://run/"))
        assertNull(deepLinkUrl(BASE, "cloudfield://run/short"))
        assertNull(deepLinkUrl(BASE, "cloudfield://run/01K4X7M2QC"))
        assertNull(deepLinkUrl(BASE, "cloudfield://run/01k4x7m2qc/../../etc"))
        assertNull(deepLinkUrl(BASE, "cloudfield://run/01k4x7m2qc&token=x"))
    }

    @Test
    fun aClaimLinkIsNotHandedToTheServersDashboard() {
        val claim = "cloudfield://claim?edge=https://edge.example.test&server=abcdefghijklmnopqrstuvwxyz#abcdefghijk23456"
        assertNull(deepLinkUrl(BASE, claim))
    }

    @Test
    fun aJoinOrClaimLinkIsOnlyForEdgeMode() {
        assertTrue(isEdgeOnlyLink(JOIN))
        assertTrue(isEdgeOnlyLink(CLAIM))
        assertFalse(isEdgeOnlyLink("cloudfield://run/01k4x7m2qc"))
        assertNull(deepLinkUrl(BASE, JOIN))
    }

    @Test
    fun edgeModeAppendsARunToTheTokenedUrlAndKeepsLinkSecretsInTheFragment() {
        assertEquals("&run=01k4x7m2qc", edgeDeepLinkSuffix("cloudfield://run/01k4x7m2qc"))
        assertNull(edgeDeepLinkSuffix("cloudfield://run/short"))
        assertEquals(
            "#join=cloudfield%3A%2F%2Fjoin%3Fedge%3Dhttps%3A%2F%2Fedge.example.test%26server%3D$SERVER%26invitation%3D$INVITATION%23$SECRET",
            edgeDeepLinkSuffix(JOIN),
        )
        assertEquals(
            "#claim=cloudfield%3A%2F%2Fclaim%3Fedge%3Dhttps%3A%2F%2Fedge.example.test%3A8443%26server%3D$SERVER%23$SECRET",
            edgeDeepLinkSuffix("cloudfield://claim?edge=https://edge.example.test:8443&server=$SERVER#$SECRET"),
        )
        assertNull(edgeDeepLinkSuffix("https://edge.example.test/"))
        assertNull(edgeDeepLinkSuffix("cloudfield://workspace/01k4x7m2qc"))
    }

    @Test
    fun anEdgeOriginIsHttpsOrLoopbackAndNothingElse() {
        fun join(edge: String) = edgeDeepLinkSuffix("cloudfield://join?edge=$edge&server=$SERVER&invitation=$INVITATION#$SECRET")

        assertNotNull(join("https://edge.example.test:443"))
        assertNotNull(join("http://localhost:8080"))
        assertNotNull(join("http://127.0.0.1:8080"))
        assertNotNull(join("http://[::1]:8080"))
        assertNotNull(join("http://127.0.0.1:80"))
        assertNull(join("http://edge.example.test"))
        assertNull(join("ftp://edge.example.test"))
        assertNull(join("javascript:alert(1)"))
        assertNull(join("https://edge.example.test/"))
        assertNull(join("https://edge.example.test/path"))
        assertNull(join("https://edge.example.test?x=1"))
        assertNull(join("https://user@edge.example.test"))
        assertNull(join("https://EDGE.example.test"))
        assertNull(join("https://edge.example.test:0443"))
        assertNull(join("https://edge.example.test:65536"))
        assertNull(join("https://127.1"))
        assertNull(join("https://edge.example.test:"))
        assertNull(join(""))
    }

    @Test
    fun everyOtherPartOfAJoinOrClaimLinkIsChecked() {
        val query = "edge=https://edge.example.test&server=$SERVER"
        assertNotNull(edgeDeepLinkSuffix("cloudfield://claim?$query#$SECRET"))
        assertNotNull(edgeDeepLinkSuffix("cloudfield://claim/?$query#$SECRET"))
        // The names and counts are exact.
        assertNull(edgeDeepLinkSuffix("cloudfield://claim?$query&invitation=$INVITATION#$SECRET"))
        assertNull(edgeDeepLinkSuffix("cloudfield://claim?$query&extra=1#$SECRET"))
        assertNull(edgeDeepLinkSuffix("cloudfield://claim?$query&server=$SERVER#$SECRET"))
        assertNull(edgeDeepLinkSuffix("cloudfield://join?$query#$SECRET"))
        assertNull(edgeDeepLinkSuffix("cloudfield://claim#$SECRET"))
        // Path, server id, invitation and fragment.
        assertNull(edgeDeepLinkSuffix("cloudfield://claim/x?$query#$SECRET"))
        assertNull(edgeDeepLinkSuffix("cloudfield://claim?edge=https://edge.example.test&server=${SERVER.uppercase()}#$SECRET"))
        assertNull(edgeDeepLinkSuffix("cloudfield://claim?edge=https://edge.example.test&server=${SERVER.dropLast(1)}#$SECRET"))
        assertNull(edgeDeepLinkSuffix(JOIN.replace(INVITATION, "inv-iiiiiiiiii")))
        assertNull(edgeDeepLinkSuffix(JOIN.replace(INVITATION, "inv-uuuuuuuuuu")))
        assertNull(edgeDeepLinkSuffix(JOIN.removeSuffix(SECRET).removeSuffix("#")))
        assertNull(edgeDeepLinkSuffix(JOIN.removeSuffix("6")))
        assertNull(edgeDeepLinkSuffix("${JOIN}2"))
        assertNull(edgeDeepLinkSuffix(JOIN.replace("#$SECRET", "#${SECRET.uppercase()}")))
        assertNull(edgeDeepLinkSuffix(JOIN.replace("cloudfield://join", "cloudfield://JOIN")))
        assertNull(edgeDeepLinkSuffix(JOIN.replace("invitation=$INVITATION", "invitation=%zz")))
    }

    @Test
    fun aCloudfieldLinkDoesWhatItsCloudfieldTwinDoes() {
        val links =
            listOf(
                "cloudfield://run/01k4x7m2qc",
                "CLOUDFIELD://run/run-7k2m9q4xbd",
                "cloudfield://run/short",
                "cloudfield://workspace/01k4x7m2qc",
                JOIN,
                CLAIM,
                "cloudfield://claim/?edge=https://edge.example.test&server=$SERVER#$SECRET",
                "cloudfield://join?edge=http://[::1]:8080&server=$SERVER&invitation=$INVITATION#$SECRET",
                JOIN.replace("cloudfield://join", "cloudfield://JOIN"),
                JOIN.removeSuffix(SECRET).removeSuffix("#"),
            )
        for (link in links) {
            val twin = "cloudfield" + link.substring("cloudfield".length)
            assertEquals(link, deepLinkUrl(BASE, link), deepLinkUrl(BASE, twin))
            assertEquals(link, isEdgeOnlyLink(link), isEdgeOnlyLink(twin))
            assertEquals(link, edgeDeepLinkSuffix(link), edgeDeepLinkSuffix(twin))
        }
        assertEquals("$BASE?run=01k4x7m2qc", deepLinkUrl(BASE, "cloudfield://run/01k4x7m2qc"))
        assertEquals("$BASE?run=01k4x7m2qc", deepLinkUrl(BASE, "CloudField://run/01k4x7m2qc"))
        assertTrue(isEdgeOnlyLink(JOIN.replace("cloudfield://", "cloudfield://")))
        assertNotNull(edgeDeepLinkSuffix(CLAIM.replace("cloudfield://", "cloudfield://")))
        assertNull(deepLinkUrl(BASE, "cloud://run/01k4x7m2qc"))
        assertNull(edgeDeepLinkSuffix(CLAIM.replace("cloudfield://", "cloudfieldcloudfield://")))
    }
}
