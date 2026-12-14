plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
}

// Keep the signed phone preview alongside, not over, the existing emulator build.
if (providers.gradleProperty("ogvPhonePreview").orNull == "true") {
    layout.buildDirectory.set(layout.projectDirectory.dir("build-cross-device"))
}

// The session link is the gomobile binding of mobile/mobileapi. Never fall back to a
// remote substitute or report a shell-only build when that input is missing.
// Override only for a verified, locally built binding (e.g. the ARM64 phone preview).
val mobileApi = providers.gradleProperty("ogvMobileApi").orNull?.let { file(it) }
    ?: layout.projectDirectory.file("libs/mobileapi.aar").asFile
check(mobileApi.isFile) {
    "MISSING_MOBILEAPI_AAR: build the gomobile binding into app/libs/mobileapi.aar first"
}

android {
    namespace = "com.opengv.controller"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.opengv.controller"
        testInstrumentationRunner = "com.opengv.controller.SessionSmoke"
        // The mobileapi binding is produced for API 29; the manifest merger enforces it.
        minSdk = 29
        targetSdk = 36
        versionCode = 12
        versionName = "0.3.8"

        // -PogvAbi=arm64 keeps a device build down to one ABI; emulator builds leave it
        // unset so both ABIs stay installable. gomobile names map onto Android ABI names.
        val abiNames = mapOf(
            "arm64" to "arm64-v8a",
            "amd64" to "x86_64",
            "386" to "x86",
            "arm" to "armeabi-v7a",
        )
        val abis = (project.findProperty("ogvAbi") as String?)
            ?.split(",")
            ?.map { it.trim() }
            ?.filter { it.isNotEmpty() }
            ?.map { abiNames[it] ?: it }
            .orEmpty()
        if (abis.isNotEmpty()) {
            ndk { abiFilters += abis }
        }
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    packaging {
        jniLibs {
            useLegacyPackaging = false
            // Preserve the producer binary; JNI identity can be checked byte for byte.
            keepDebugSymbols += "**/libgojni.so"
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
    }
}

dependencies {
    implementation(files(mobileApi))
    implementation("androidx.compose.ui:ui:1.10.6")
    implementation("androidx.compose.foundation:foundation:1.10.6")
    implementation("androidx.compose.material3:material3:1.3.2")
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.navigation:navigation-compose:2.9.8")
}
