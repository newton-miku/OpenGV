package com.opengv.controller.account

import android.app.Activity
import android.content.ComponentName
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.os.Build
import android.provider.MediaStore
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner

// No CAMERA/storage permission, output URI, scanner app, or extras from the login.
// Android 11+ restricts implicit image capture to system cameras. Let the OS
// resolve it: package visibility may hide a working camera from queries.
// On Android 10 use an explicit, system-only match instead.
@Suppress("DEPRECATION")
private fun cameraIntent(pm: PackageManager): Intent? {
    val intent = Intent(MediaStore.ACTION_IMAGE_CAPTURE)
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) return intent
    val flags = PackageManager.MATCH_DEFAULT_ONLY or PackageManager.MATCH_SYSTEM_ONLY
    val cameras = pm.queryIntentActivities(intent, flags).mapNotNull { it.activityInfo }
        .filter { it.exported && it.enabled }
    val camera = cameras.singleOrNull() ?: run {
        val preferred = pm.resolveActivity(intent, flags)?.activityInfo ?: return null
        cameras.firstOrNull { it.packageName == preferred.packageName && it.name == preferred.name }
    } ?: return null
    return intent.setComponent(ComponentName(camera.packageName, camera.name))
}

// Composed only for one specific, explicitly requested capture. An old activity
// result has neither an input field nor a decision it can act on.
@Composable
internal fun AccountQrCamera(flow: QrLoginFlow, shown: QrStep.Camera) {
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        if (result.resultCode != Activity.RESULT_OK) {
            flow.photo(shown, null)
        } else {
            flow.photo(shown) {
                // Ignore all text/URLs, never open a returned URI or store an image.
                @Suppress("DEPRECATION")
                val bitmap = result.data?.extras?.get("data") as? Bitmap ?: return@photo null
                try {
                    val w = bitmap.width
                    val h = bitmap.height
                    if (w !in QR_PREVIEW_SIZE || h !in QR_PREVIEW_SIZE) return@photo null
                    val pixels = IntArray(w * h)
                    bitmap.getPixels(pixels, 0, w, 0, 0, w, h)
                    qrFromPreview(w, h, pixels)
                } finally {
                    bitmap.recycle()
                }
            }
        }
    }
    LaunchedEffect(shown) {
        if (flow.step.value !== shown) return@LaunchedEffect
        if (lifecycle.currentState != Lifecycle.State.RESUMED) {
            flow.close()
            return@LaunchedEffect
        }
        try {
            val intent = cameraIntent(context.packageManager)
            if (intent == null) flow.cameraUnavailable(shown) else camera.launch(intent)
        } catch (_: RuntimeException) {
            flow.cameraUnavailable(shown)
        }
    }
}
