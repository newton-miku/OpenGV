package org.opengv.controller.home

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.security.KeyStore
import java.security.MessageDigest
import java.util.Base64
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey

/** Marker for local secure-storage failures. Provider errors and their data never reach the UI. */
internal class VaultFault : Exception()

internal class AccountVault(context: Context) {
    private val prefs = context.getSharedPreferences("opengv.account.v1", Context.MODE_PRIVATE)
    private val provider = "AndroidKeyStore"
    private val bearerAlias = "org.opengv.controller.account.v1.bearer"
    private val originEntry = "origin"
    private val bearerEntry = "bearer-box"

    private inline fun <T> local(block: () -> T): T = try { block() } catch (_: Exception) { throw VaultFault() }
    private fun store() = KeyStore.getInstance(provider).apply { load(null) }

    private fun key(alias: String, create: Boolean): SecretKey {
        val store = store()
        if (store.containsAlias(alias)) return store.getKey(alias, null) as SecretKey
        check(create) // An unreadable existing box must not silently become a new identity.
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, provider)
        gen.init(KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setRandomizedEncryptionRequired(true).setKeySize(256).build())
        return gen.generateKey()
    }

    fun lastOrigin(): String? = local {
        val raw = prefs.getString(originEntry, null)
        if (raw == null) check(!prefs.contains(bearerEntry)) else check(AccountPolicy.origin(raw) == raw)
        raw
    }

    fun hasBearer(): Boolean = local { prefs.contains(bearerEntry) }

    fun installation(origin: String): String = local {
        require(AccountPolicy.origin(origin) == origin)
        val hash = MessageDigest.getInstance("SHA-256").digest(origin.toByteArray(Charsets.US_ASCII))
        val id = Base64.getUrlEncoder().withoutPadding().encodeToString(hash)
        val entry = "installation.$id"
        val alias = "org.opengv.controller.account.v1.$entry"
        val existing = prefs.getString(entry, null)
        if (existing != null) AccountCipher.open(key(alias, false), origin, AccountCipher.Use.INSTALLATION, existing)
        else {
            check(!store().containsAlias(alias)) // Existing Keystore identity but missing ciphertext: fail closed.
            val fresh = AccountPolicy.freshSecret()
            val box = AccountCipher.seal(key(alias, true), origin, AccountCipher.Use.INSTALLATION, fresh)
            check(prefs.edit().putString(entry, box).commit())
            fresh
        }
    }

    fun save(origin: String, token: String, commitIfCurrent: (() -> Unit) -> Boolean): Boolean = local {
        require(AccountPolicy.origin(origin) == origin && AccountPolicy.validSecret(token))
        check(!hasBearer()) // Switching accounts requires explicit local sign-out first.
        val box = AccountCipher.seal(key(bearerAlias, true), origin, AccountCipher.Use.BEARER, token)
        val editor = prefs.edit().putString(originEntry, origin).putString(bearerEntry, box)
        commitIfCurrent { check(editor.commit()) }
    }

    fun bearer(origin: String): String = local {
        check(origin == lastOrigin())
        val box = checkNotNull(prefs.getString(bearerEntry, null))
        AccountCipher.open(key(bearerAlias, false), origin, AccountCipher.Use.BEARER, box)
    }

    // Even if a write fails, try both ways of invalidating the bearer. Keep the installation marker.
    fun forget() = local {
        val keyGone = try { store().let { if (it.containsAlias(bearerAlias)) it.deleteEntry(bearerAlias) }; true }
            catch (_: Exception) { false }
        val edit = prefs.edit().remove(bearerEntry)
        // A damaged origin is not an editable draft and must not be used for a future login.
        val originOK = try { prefs.getString(originEntry, null)?.let { AccountPolicy.origin(it) == it } != false }
            catch (_: Exception) { false }
        if (!originOK) edit.remove(originEntry)
        val boxGone = edit.commit()
        check(keyGone && boxGone)
    }
}
