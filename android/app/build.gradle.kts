plugins {
    alias(libs.plugins.android.application)
}

// The release tag and a code that rises with every release, passed in by
// `make android`. A bare Gradle invocation - Android Studio, a contributor
// checking a change - needs neither.
val cloudfieldVersionName = providers.gradleProperty("cloudfieldVersionName").getOrElse("dev")
val cloudfieldVersionCode = providers.gradleProperty("cloudfieldVersionCode").getOrElse("1").toInt()

// Release signing comes from the environment; the four names are the release
// workflow's secrets. Reading them at configuration time is the only option -
// AGP's signing properties are eager, not lazy.
val signingVariables =
    listOf(
        "ANDROID_KEYSTORE_FILE",
        "ANDROID_KEYSTORE_PASSWORD",
        "ANDROID_KEY_ALIAS",
        "ANDROID_KEY_PASSWORD",
    )

fun signingVariable(name: String): String? =
    providers.environmentVariable(name).orNull?.takeIf { it.isNotBlank() }

val signingMissing = signingVariables.filter { signingVariable(it) == null }

// All four or none. None at all is the unsigned build a pull request makes; a
// partial set is a mistake, and finding out from an unsigned artifact days
// later is worse than stopping here.
if (signingMissing.isNotEmpty() && signingMissing.size < signingVariables.size) {
    throw GradleException(
        "Android release signing needs all of ${signingVariables.joinToString(", ")}. " +
            "Not set: ${signingMissing.joinToString(", ")}.",
    )
}

val keystore = signingVariable("ANDROID_KEYSTORE_FILE")?.let(::file)
if (keystore != null && !keystore.isFile) {
    throw GradleException("ANDROID_KEYSTORE_FILE does not name a file: $keystore")
}

android {
    namespace = "ai.cloudfield.android"
    // The only platform and build-tools revision the pinned container carries,
    // so the build downloads no SDK package.
    compileSdk = 36
    buildToolsVersion = "36.0.0"

    defaultConfig {
        // 26 is where adaptive launcher icons and the modern WebView start.
        minSdk = 26
        targetSdk = 36
        versionCode = cloudfieldVersionCode
        versionName = cloudfieldVersionName
    }

    // One source, two apps. Android keys an app by its id, so the id the app
    // had before the rename is a separate install that stays a full app until
    // the releases drop its file.
    flavorDimensions += "id"
    productFlavors {
        create("cloudfield") {
            dimension = "id"
            applicationId = "ai.cloudfield.android"
        }
        create("cloudfield") {
            dimension = "id"
            applicationId = "ai.cloudfield.android"
        }
    }

    signingConfigs {
        if (keystore != null) {
            create("release") {
                storeFile = keystore
                storePassword = signingVariable("ANDROID_KEYSTORE_PASSWORD")
                keyAlias = signingVariable("ANDROID_KEY_ALIAS")
                keyPassword = signingVariable("ANDROID_KEY_PASSWORD")
                // No device that can install a minSdk 26 APK needs the JAR
                // signature; v2 and v3 cover all of them.
                enableV1Signing = false
                enableV2Signing = true
                enableV3Signing = true
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            // With the keystore variables absent this is null and the APK
            // comes out unsigned rather than signed with the debug key.
            // `make android` names the file for what it is and the release
            // workflow refuses to publish it.
            signingConfig = signingConfigs.findByName("release")
        }
    }

    // Generated alongside the two native CLI binaries by make android-cli.
    sourceSets.getByName("main").assets.srcDir(layout.buildDirectory.dir("generated/cloudfield-notices").get().asFile)

    packaging {
        jniLibs {
            // libcloudfield.so is the CLI, an executable rather than a library.
            // Android runs a process from a file, so the installer has to
            // extract it into nativeLibraryDir.
            useLegacyPackaging = true
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    implementation(libs.androidx.activity)
    implementation(libs.androidx.core)
    implementation(libs.androidx.webkit)
    implementation(libs.unifiedpush.connector)
    testImplementation(libs.json)
    testImplementation(libs.junit)
}
