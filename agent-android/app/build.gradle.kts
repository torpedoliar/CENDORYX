plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "id.cendoryx.agent"
    compileSdk = 34
    // build-tools: AGP 8.13 default (35.0.0, installed); 34.0.0 is below its minimum.

    defaultConfig {
        applicationId = "id.cendoryx.agent"
        minSdk = 26
        targetSdk = 34
        versionCode = 2
        versionName = "0.2.0-agent-loop"
    }

    buildTypes {
        debug {
            // Debug builds may enroll against a cleartext dev server on loopback/emulator hosts only.
            buildConfigField("boolean", "ALLOW_CLEARTEXT_DEV", "true")
        }
        release {
            isMinifyEnabled = false
            buildConfigField("boolean", "ALLOW_CLEARTEXT_DEV", "false")
            // No release signing config on purpose: the production key is not created yet (ADR 0030).
        }
    }

    buildFeatures {
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }

    testOptions {
        unitTests.isReturnDefaultValues = false
    }
}

dependencies {
    // WorkManager owns the 15-minute heartbeat, the post-enroll pass and the boot pass
    // (ADR 0035). It is the agent's only runtime dependency: HTTP stays on
    // HttpURLConnection and JSON on core/Json.kt, so the core remains JVM-testable.
    implementation("androidx.work:work-runtime-ktx:2.9.1")
    // BouncyCastle for PKCS#10 CSR structure (ADR 0032 §2). The key lives in Android
    // Keystore; BC only assembles/parses the request, it never sees a real secret.
    implementation("org.bouncycastle:bcpkix-jdk15on:1.70")

    testImplementation("junit:junit:4.13.2")
}
