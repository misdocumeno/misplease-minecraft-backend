plugins {
    id("misplease.velocity")
}

dependencies {
    implementation(libs.lettuce.core)
    testImplementation(kotlin("test"))
}

tasks.shadowJar {
    val libPackage = "${project.group}.shaded"
    relocate("io.lettuce.", "$libPackage.io.lettuce.")
    relocate("io.netty.", "$libPackage.io.netty.")
}
