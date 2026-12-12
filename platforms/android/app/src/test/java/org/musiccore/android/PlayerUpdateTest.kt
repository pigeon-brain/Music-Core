package org.musiccore.android

import android.app.Activity
import android.content.pm.PackageInfo
import android.content.pm.Signature
import android.content.pm.SigningInfo
import android.os.Looper
import android.provider.Settings
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadow.api.Shadow
import org.robolectric.shadows.ShadowSigningInfo
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class PlayerUpdateTest {
    private val activity = Robolectric.buildActivity(Activity::class.java).setup().get()
    private val profiles = ConnectionProfiles(activity, CoreApi(activity))
    private val root = File(activity.cacheDir,"player-update").apply { mkdirs() }
    private val apk = File(root,"update.apk")
    private val receipt = File(root,"candidate.json")

    private fun stage(version:String) {
        val signature = Signature(byteArrayOf(1,2,3))
        fun info(code:Int,name:String) = PackageInfo().apply {
            packageName = activity.packageName
            setLongVersionCode(code.toLong())
            versionName = name
            signingInfo = SigningInfo().also {
                Shadow.extract<ShadowSigningInfo>(it).setSignatures(arrayOf(signature))
            }
        }
        val pm = shadowOf(activity.packageManager)
        pm.installPackage(info(BuildConfig.VERSION_CODE,BuildConfig.VERSION_NAME))
        pm.setPackageArchiveInfo(apk.absolutePath,info(BuildConfig.VERSION_CODE+1,"$version-dev"))
        pm.setCanRequestPackageInstalls(false)
        val payload = "synthetic-apk".toByteArray()
        apk.writeBytes(payload)
        receipt.writeText(JSONObject().put("version",version).put("bytes",payload.size)
            .put("sha256",OfflineStore.sha256(payload)).toString())
    }

    private fun pump(done:()->Boolean) {
        repeat(400) {
            shadowOf(Looper.getMainLooper()).idle()
            if(done())return
            Thread.sleep(5)
        }
        fail("Player update did not finish")
    }

    private fun install(update:PlayerUpdate):JSONObject {
        val result = CoroutineScope(Dispatchers.Main.immediate).async { update.install() }
        pump { result.isCompleted }
        return runBlocking { result.await() }
    }

    @Test fun corruptCandidateBecomesDownloadableAgainWithoutRestart() {
        val version = "0.5.1"
        stage(version)
        PlayerUpdate(activity,profiles).use { update ->
            pump { update.snapshot().getString("phase")=="ready" }
            assertEquals(version,update.snapshot().getString("version"))
            assertThrows(IllegalStateException::class.java) { runBlocking { update.install("0.5.2") } }
            assertEquals("ready",update.snapshot().getString("phase"))
            assertNull(shadowOf(activity).nextStartedActivity)
            assertTrue(install(update).getBoolean("permissionRequired"))
            assertEquals(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,shadowOf(activity).nextStartedActivity.action)
            assertTrue(apk.isFile)
            apk.writeBytes(ByteArray(apk.length().toInt()))

            val failed = install(update)
            assertEquals("error",failed.getString("phase"))
            assertFalse(apk.exists())
            assertFalse(receipt.exists())
            assertNull(shadowOf(activity).nextStartedActivity)
            update.download(version)
            // The fixture has no server. A different error proves the same version can be requested again.
            pump { update.snapshot().optString("message")!="" && update.snapshot().optString("message")!=failed.getString("message") }
        }
    }

    @Test fun reopeningClearsInvalidReceiptAndAbandonedTemporaryFiles() {
        apk.writeText("unusable apk")
        receipt.writeText("invalid json")
        val partials = listOf(File(root,"update.part"),File(root,"candidate.part"))
        partials.forEach { it.writeText("partial") }
        PlayerUpdate(activity,profiles).use { update ->
            pump { !apk.exists()&&!receipt.exists()&&partials.none { it.exists() } }
            assertEquals("idle",update.snapshot().getString("phase"))
        }
    }
}
