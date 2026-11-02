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
        versionCode = 1
        versionName = "0.1.0-skeleton"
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
    testImplementation("junit:junit:4.13.2")
}
