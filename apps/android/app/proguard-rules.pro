# kotlinx.serialization: keep generated serializers for @Serializable classes (contracts + app).
-keepattributes *Annotation*, InnerClasses
-dontnote kotlinx.serialization.**
-keepclassmembers @kotlinx.serialization.Serializable class ** {
    static ** Companion;
    *** Companion;
    kotlinx.serialization.KSerializer serializer(...);
}
-keep,includedescriptorclasses class com.squelch.contracts.**$$serializer { *; }
-keep,includedescriptorclasses class com.example.squelch.**$$serializer { *; }

# MapLibre and RevenueCat ship consumer rules; OkHttp needs none beyond its own.
-dontwarn org.conscrypt.**
-dontwarn org.bouncycastle.**
-dontwarn org.openjsse.**
