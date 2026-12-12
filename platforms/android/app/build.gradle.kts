plugins { id("com.android.application") }

abstract class ControllerBundle : DefaultTask() {
    @get:InputDirectory abstract val sourceDir: DirectoryProperty
    @get:OutputDirectory abstract val outputDir: DirectoryProperty
    @get:Inject abstract val files: FileSystemOperations
    @TaskAction fun bundle() {
        check(sourceDir.file("index.html").get().asFile.isFile) { "Build the common Controller before packaging Android." }
        files.sync { from(sourceDir) { into("controller") }; into(outputDir) }
    }
}
val controllerBundle = tasks.register<ControllerBundle>("controllerBundle") {
    sourceDir.set(rootProject.layout.projectDirectory.dir("../../controller/dist"))
    outputDir.set(layout.buildDirectory.dir("generated/controllerAssets"))
}
val updatePublicKey = providers.fileContents(rootProject.layout.projectDirectory.file("../desktop/player-update-ed25519.pub"))
    .asText.map { pem -> pem.lineSequence().filterNot { it.startsWith("-----") }.joinToString("").trim() }

android {
    namespace = "org.musiccore.android"
    compileSdk = 36
    defaultConfig {
        applicationId = "org.musiccore.android"
        minSdk = 26
        targetSdk = 36
        versionCode = 137
        versionName = "0.7.8-dev"
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        val coreUrl = providers.gradleProperty("coreUrl").getOrElse("")
        buildConfigField("String", "DEFAULT_CORE_URL", "\"${coreUrl.replace("\\", "\\\\").replace("\"", "\\\"")}\"")
        val publisherKey = updatePublicKey.get()
        check(publisherKey.matches(Regex("[A-Za-z0-9+/]{59}="))) { "Invalid player update public key." }
        buildConfigField("String", "PLAYER_UPDATE_ED25519_SPKI", "\"$publisherKey\"")
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    buildFeatures { buildConfig = true }
    testOptions {
        unitTests.isIncludeAndroidResources = true
        val robolectricRepository = providers.environmentVariable("ROBOLECTRIC_DEPENDENCY_REPO_URL")
        unitTests.all { task ->
            robolectricRepository.orNull?.let { url ->
                task.systemProperty("robolectric.dependency.repo.url", url)
            }
            task.testLogging.exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
            task.jvmArgs(listOf("java.lang","java.util","java.io","java.net","java.security","java.text","jdk.internal.access").map {"--add-opens=java.base/$it=ALL-UNNAMED"})
        }
    }
}

androidComponents {
    onVariants(selector().all()) { variant ->
        checkNotNull(variant.sources.assets).addGeneratedSourceDirectory(controllerBundle) { it.outputDir }
    }
}

dependencies {
    implementation("androidx.core:core:1.16.0")
    implementation("androidx.webkit:webkit:1.17.1")
    implementation("androidx.media3:media3-exoplayer:1.10.1")
    implementation("androidx.media3:media3-datasource-okhttp:1.10.1")
    implementation("androidx.media3:media3-session:1.10.1")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")
    implementation("androidx.work:work-runtime-ktx:2.12.0")
    implementation("com.google.crypto.tink:tink-android:1.24.0")
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
    testImplementation("org.robolectric:robolectric:4.17")
    androidTestImplementation("androidx.test:runner:1.7.0")
    androidTestImplementation("androidx.test.ext:junit:1.3.0")
}
