package com.mrpoundsign.poundcontrol.wear

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.os.Looper
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import com.google.android.gms.wearable.MessageEvent
import com.mrpoundsign.poundcontrol.protocol.DeckDial
import com.mrpoundsign.poundcontrol.protocol.DeckProfile
import com.mrpoundsign.poundcontrol.protocol.DeckSlot
import com.mrpoundsign.poundcontrol.protocol.DeckSnapshot
import com.mrpoundsign.poundcontrol.protocol.WatchStatusMessage
import com.mrpoundsign.poundcontrol.protocol.WearProtocol
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assume
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.io.FileOutputStream

@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = "w227dp-h227dp-round-xhdpi")
class WearDocShotsTest {

    private class FakeMessageEvent(
        private val msgPath: String,
        private val payload: ByteArray,
    ) : MessageEvent {
        override fun getRequestId(): Int = 1
        override fun getPath(): String = msgPath
        override fun getData(): ByteArray = payload
        override fun getSourceNodeId(): String = "docshot-phone-node"
    }

    @Test
    fun generateWearDocShots() {
        Assume.assumeTrue(
            "Run with -Ddocshots=true to generate Wear OS screenshots",
            System.getProperty("docshots") == "true",
        )

        val outDir = System.getProperty("docshots.outDir")
            ?.takeIf { it.isNotBlank() }
            ?.let(::File)
            ?: File("../../../docs/screenshots").canonicalFile
        outDir.mkdirs()

        val controller = Robolectric.buildActivity(WearMainActivity::class.java).create()
        val activity = controller.get()

        val status = WatchStatusMessage(
            state = WatchStatusMessage.STATE_LIVE,
            detail = "Phone Relay",
        )
        activity.onMessageReceived(
            FakeMessageEvent(
                WearProtocol.PATH_STATUS,
                status.toJson().toByteArray(Charsets.UTF_8),
            ),
        )

        val snapshot = DeckSnapshot(
            activeProfileId = "default",
            activeProfileName = "Default",
            followHost = false,
            profiles = listOf(
                DeckProfile(id = "default", name = "Default"),
                DeckProfile(id = "audio", name = "Audio & Media"),
            ),
            cols = 3,
            rows = 2,
            dials = 3,
            pageIndex = 0,
            pageCount = 2,
            pageName = "Page 1",
            folderPath = emptyList(),
            inFolder = false,
            slots = linkedMapOf(
                "0,0" to DeckSlot(
                    assigned = true,
                    title = "Gaming",
                    subtitle = "ACTIVE",
                    color = "#38BDF8",
                    state = 1,
                ),
                "0,1" to DeckSlot(
                    assigned = true,
                    title = "Chat",
                    subtitle = "Ready",
                    color = "#0284C7",
                ),
                "0,2" to DeckSlot(
                    assigned = true,
                    title = "BRB",
                    subtitle = "Ready",
                    color = "#6366F1",
                ),
                "1,0" to DeckSlot(
                    assigned = true,
                    title = "Mic",
                    subtitle = "LIVE",
                    color = "#22C55E",
                    state = 1,
                ),
                "1,1" to DeckSlot(
                    assigned = true,
                    title = "LIVE",
                    subtitle = "ON AIR",
                    color = "#EF4444",
                    state = 1,
                ),
                "1,2" to DeckSlot(
                    assigned = true,
                    title = "Clip",
                    subtitle = "ACTIVE",
                    color = "#F59E0B",
                    state = 1,
                ),
            ),
            dialSlots = listOf(
                DeckDial(
                    index = 0,
                    assigned = true,
                    title = "Mic Gain",
                    value = "90%",
                    color = "#38BDF8",
                    hasIndicator = true,
                    indicatorPct = 90.0,
                ),
                DeckDial(
                    index = 1,
                    assigned = true,
                    title = "Game Audio",
                    value = "65%",
                    color = "#0EA5E9",
                    hasIndicator = true,
                    indicatorPct = 65.0,
                ),
                DeckDial(
                    index = 2,
                    assigned = true,
                    title = "Soundboard",
                    value = "80%",
                    color = "#A855F7",
                    hasIndicator = true,
                    indicatorPct = 80.0,
                ),
            ),
        )

        activity.onMessageReceived(
            FakeMessageEvent(
                WearProtocol.PATH_SNAPSHOT,
                snapshot.toCompactWatchJson().toByteArray(Charsets.UTF_8),
            ),
        )
        Shadows.shadowOf(Looper.getMainLooper()).idle()

        captureRoundWatchPng(activity, File(outDir, "wear-keys.png"))

        val contentRoot = activity.findViewById<ViewGroup>(android.R.id.content).getChildAt(0)
        val dialsBtn = findTextViewByText(contentRoot, "⇄ Dials")
        assertNotNull("Expected '⇄ Dials' toggle button in WearMainActivity", dialsBtn)
        dialsBtn!!.performClick()
        Shadows.shadowOf(Looper.getMainLooper()).idle()

        captureRoundWatchPng(activity, File(outDir, "wear-dials.png"))
    }

    private fun findTextViewByText(view: View, target: String): TextView? {
        if (view is TextView && view.text?.toString() == target) {
            return view
        }
        if (view is ViewGroup) {
            for (i in 0 until view.childCount) {
                val found = findTextViewByText(view.getChildAt(i), target)
                if (found != null) return found
            }
        }
        return null
    }

    private fun captureRoundWatchPng(activity: WearMainActivity, outFile: File) {
        val screenPx = 454
        val framePx = 480
        val content = activity.findViewById<ViewGroup>(android.R.id.content).getChildAt(0)
        val spec = View.MeasureSpec.makeMeasureSpec(screenPx, View.MeasureSpec.EXACTLY)
        content.measure(spec, spec)
        content.layout(0, 0, screenPx, screenPx)

        val screenBmp = Bitmap.createBitmap(screenPx, screenPx, Bitmap.Config.ARGB_8888)
        val screenCanvas = Canvas(screenBmp)
        content.draw(screenCanvas)

        val framedBmp = Bitmap.createBitmap(framePx, framePx, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(framedBmp)
        canvas.drawColor(Color.TRANSPARENT)

        val center = framePx / 2f
        val bezelRadius = framePx / 2f - 2f
        val screenRadius = screenPx / 2f

        val bezelPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = 0xFF141821.toInt()
            style = Paint.Style.FILL
        }
        canvas.drawCircle(center, center, bezelRadius, bezelPaint)

        val rimPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = 0xFF334155.toInt()
            style = Paint.Style.STROKE
            strokeWidth = 3f
        }
        canvas.drawCircle(center, center, bezelRadius - 1.5f, rimPaint)

        val clipPath = Path().apply {
            addCircle(center, center, screenRadius, Path.Direction.CW)
        }
        canvas.save()
        canvas.clipPath(clipPath)
        val offset = (framePx - screenPx) / 2f
        canvas.drawBitmap(screenBmp, offset, offset, null)
        canvas.restore()

        val innerRimPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = 0xFF1E293B.toInt()
            style = Paint.Style.STROKE
            strokeWidth = 2f
        }
        canvas.drawCircle(center, center, screenRadius, innerRimPaint)

        FileOutputStream(outFile).use { fos ->
            val ok = framedBmp.compress(Bitmap.CompressFormat.PNG, 100, fos)
            assertTrue("Failed to encode PNG ${outFile.absolutePath}", ok)
        }
        screenBmp.recycle()
        framedBmp.recycle()
    }
}
