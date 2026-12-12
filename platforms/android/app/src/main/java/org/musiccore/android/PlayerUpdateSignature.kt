package org.musiccore.android

import com.google.crypto.tink.subtle.Ed25519Verify
import java.util.Base64

internal object PlayerUpdateSignature {
    private val signaturePattern = Regex("[A-Za-z0-9+/]{86}==")
    // RFC 8410 SubjectPublicKeyInfo prefix for a raw 32-byte Ed25519 public key.
    private val spkiPrefix = byteArrayOf(0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00)
    private val publisher by lazy { verifier(BuildConfig.PLAYER_UPDATE_ED25519_SPKI) }

    internal fun verifier(encodedKey: String): (ByteArray, String?) -> Unit {
        val spki = Base64.getDecoder().decode(encodedKey)
        require(spki.size == spkiPrefix.size + 32 && spki.copyOf(spkiPrefix.size).contentEquals(spkiPrefix))
        val verifier = Ed25519Verify(spki.copyOfRange(spkiPrefix.size, spki.size))
        return { bytes, signature ->
            require(signature != null && signaturePattern.matches(signature)) { "업데이트 서명을 확인하지 못했습니다." }
            val decoded = Base64.getDecoder().decode(signature)
            require(Base64.getEncoder().encodeToString(decoded) == signature) { "업데이트 서명을 확인하지 못했습니다." }
            verifier.verify(decoded, bytes)
        }
    }

    fun verify(bytes: ByteArray, signature: String?) = publisher(bytes, signature)
}
