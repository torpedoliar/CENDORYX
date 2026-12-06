import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// Release signing is opt-in: the build reads ../keys/keystore.properties (gitignored, see
// docs/runbooks/release-keys.md) when present and falls back to an UNSIGNED release build
// otherwise, so CI and fresh clones still build. The property file is never committed.
val releaseProps = rootProject.file("../keys/keystore.properties")
val releaseSigning = if (releaseProps.exists()) {
    Properties().apply { releaseProps.inputStream().use { load(it) } }
} else null

android {
    namespace = "id.cendoryx.agent"
    compileSdk = 34
    // build-tools: AGP 8.13 default (35.0.0, installed); 34.0.0 is below its minimum.

    defaultConfig {
        applicationId = "id.cendoryx.agent"
        minSdk = 26
        targetSdk = 34
        // -PcdxVersionCode=N and -PcdxVersionName=X.Y.Z let the release pipeline build a
        // strictly newer agent without editing this file (T8 / Task 15, ADR 0015).
        versionCode = (project.findProperty("cdxVersionCode") as String?)?.toInt() ?: 10
        versionName = (project.findProperty("cdxVersionName") as String?) ?: "0.2.0-agent-loop"
    }

    signingConfigs {
        if (releaseSigning != null) {
            create("release") {
                storeFile = rootProject.file(releaseSigning.getProperty("storeFile"))
                storePassword = releaseSigning.getProperty("storePassword")
                keyAlias = releaseSigning.getProperty("keyAlias")
                keyPassword = releaseSigning.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        debug {
            // Debug builds may enroll against a cleartext dev server on loopback/emulator hosts only.
            buildConfigField("boolean", "ALLOW_CLEARTEXT_DEV", "true")
        }
        release {
            isMinifyEnabled = false
            buildConfigField("boolean", "ALLOW_CLEARTEXT_DEV", "false")
            // Signed only when keys/keystore.properties is present (operator machine / release
            // pipeline with the secret mounted). CI without the key still builds unsigned.
            if (releaseSigning != null) {
                signingConfig = signingConfigs.getByName("release")
            }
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
        unitTests.isIncludeAndroidResources = true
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
    testImplementation("androidx.work:work-testing:2.9.1")
    // Robolectric's newer bouncycastle shadows bcpkix 1.70 on the test classpath (Pkcs10Test).
    testImplementation("org.robolectric:robolectric:4.14.1") { exclude(group = "org.bouncycastle") }
}

// Left alone, Robolectric downloads android-all from Maven Central itself at test time —
// outside Gradle's cache, with no retry (CI run 46559251730 died on HTTP 429). Gradle resolves
// it instead, cached in ~/.gradle/caches with everything else, and Robolectric runs offline.
val robolectricJarDir = layout.buildDirectory.dir("robolectric-jars")
val syncRobolectricJars = tasks.register<Sync>("syncRobolectricJars") {
    // android-all jars for Robolectric 4.14.1: SDK 34 runs @Config(sdk = [34]); SDK 35 (its
    // newest) is also loaded to parse app resources. Bump these together with Robolectric.
    // One detached configuration each: in a shared one Gradle would keep only the newer version.
    listOf("14-robolectric-10818077-i7", "15-robolectric-12650502-i7").forEach { v ->
        from(configurations.detachedConfiguration(
            dependencies.create("org.robolectric:android-all-instrumented:$v")
        ).apply { isTransitive = false })
    }
    into(robolectricJarDir)
}
tasks.withType<Test>().configureEach {
    inputs.files(syncRobolectricJars)
    systemProperty("robolectric.offline", "true")
    systemProperty("robolectric.dependency.dir", robolectricJarDir.get().asFile.absolutePath)
}
