package org.opengv.controller.home

import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Keys come from AndroidKeyStore in production; their bytes are never exported. */
internal object AccountCipher {
    enum class Use { BEARER, INSTALLATION }
    private const val ALGORITHM = "AES/GCM/NoPadding"
    private const val IV_SIZE = 12
    private val encoder = Base64.getUrlEncoder().withoutPadding()

    private fun aad(origin: String, use: Use): ByteArray {
        require(AccountPolicy.origin(origin) == origin)
        return "org.opengv.controller/v1/${use.name}/$origin".toByteArray(Charsets.US_ASCII)
    }

    fun seal(key: SecretKey, origin: String, use: Use, secret: String): String {
        require(AccountPolicy.validSecret(secret))
        val cipher = Cipher.getInstance(ALGORITHM)
        cipher.init(Cipher.ENCRYPT_MODE, key) // Random IV from the provider; never reuse a caller IV.
        check(cipher.iv.size == IV_SIZE)
        cipher.updateAAD(aad(origin, use))
        val bytes = secret.toByteArray(Charsets.US_ASCII)
        return try { encoder.encodeToString(cipher.iv + cipher.doFinal(bytes)) } finally { bytes.fill(0) }
    }

    fun open(key: SecretKey, origin: String, use: Use, sealed: String): String {
        require(sealed.length == 95) // 12-byte IV + 43 ASCII octets + 16-byte tag.
        val bytes = Base64.getUrlDecoder().decode(sealed)
        require(bytes.size == 71 && encoder.encodeToString(bytes) == sealed)
        val cipher = Cipher.getInstance(ALGORITHM)
        cipher.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, bytes, 0, IV_SIZE))
        cipher.updateAAD(aad(origin, use))
        val clear = cipher.doFinal(bytes, IV_SIZE, bytes.size - IV_SIZE)
        return try { String(clear, Charsets.US_ASCII).also { require(AccountPolicy.validSecret(it)) } }
        finally { clear.fill(0) }
    }
}
