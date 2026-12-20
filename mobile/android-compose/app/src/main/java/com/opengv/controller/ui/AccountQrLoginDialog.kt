package com.opengv.controller.account

import android.os.SystemClock
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Checkbox
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.SecureFlagPolicy
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.opengv.controller.ui.*
import kotlinx.coroutines.delay

@Composable
internal fun AccountQrLoginDialog(
    flow: QrLoginFlow,
    username: String,
    origin: String,
    onClose: () -> Unit,
) {
    val step = flow.step.collectAsState().value
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(flow, lifecycle) {
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_PAUSE, Lifecycle.Event.ON_STOP -> flow.pause()
                Lifecycle.Event.ON_DESTROY -> flow.close()
                else -> Unit
            }
        }
        lifecycle.addObserver(observer)
        if (lifecycle.currentState != Lifecycle.State.RESUMED) flow.close()
        onDispose {
            lifecycle.removeObserver(observer)
            flow.close()
        }
    }
    if (step === QrStep.Closed) {
        LaunchedEffect(flow) { onClose() }
        return
    }
    if (step is QrStep.Camera) key(step) { AccountQrCamera(flow, step) }
    Dialog(
        onDismissRequest = flow::close,
        properties = DialogProperties(
            securePolicy = SecureFlagPolicy.SecureOn,
            dismissOnClickOutside = false,
            usePlatformDefaultWidth = false,
        ),
    ) {
        val view = LocalView.current
        DisposableEffect(view) {
            val previous = view.filterTouchesWhenObscured
            view.filterTouchesWhenObscured = true
            onDispose { view.filterTouchesWhenObscured = previous }
        }
        Box(Modifier.safeDrawingPadding().imePadding().padding(16.dp), contentAlignment = Alignment.Center) {
            val scroll = key(step.javaClass) { rememberScrollState() }
            Column(
                Modifier.widthIn(max = 440.dp).fillMaxWidth()
                    .background(Panel, RoundedCornerShape(20.dp))
                    .verticalScroll(scroll).padding(20.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Text(if (step is QrStep.Target) "确认电脑登录" else "扫码登录电脑",
                    fontWeight = FontWeight.SemiBold, fontSize = 20.sp, color = Ink)
                if (step is QrStep.Input || step is QrStep.Target) {
                    Column {
                        Text("当前账号 · $username", color = Ink, fontSize = 14.sp)
                        Text(origin, color = InkDim, fontSize = 13.sp)
                    }
                }
                when (step) {
                    is QrStep.Input -> QrLoginImport(flow, step)
                    is QrStep.Camera -> Text("等待系统相机返回…", color = Ink)
                    is QrStep.Decoding -> {
                        LinearProgressIndicator(Modifier.fillMaxWidth())
                        Text("正在本机识别二维码…", color = Ink)
                    }
                    is QrStep.Working -> {
                        LinearProgressIndicator(Modifier.fillMaxWidth())
                        Text(if (step.reading) "正在查看登录申请…" else "正在提交决定…", color = Ink)
                    }
                    is QrStep.Target -> QrLoginDecision(flow, step)
                    is QrStep.Approved -> {
                        Text("已批准，请在这台电脑上输入确认码", color = Ink)
                        Text(step.name, color = Ink, fontWeight = FontWeight.SemiBold)
                        Text(step.code, color = BrandDeep, fontFamily = FontFamily.Monospace, fontSize = 34.sp,
                            letterSpacing = 3.sp, fontWeight = FontWeight.Bold, textAlign = TextAlign.Center,
                            modifier = Modifier.fillMaxWidth().background(SelectedBg, RoundedCornerShape(12.dp))
                                .padding(vertical = 14.dp))
                        QrRemaining(flow, step.until)
                        Text("仅限眼前的电脑手动输入，切勿转告他人。输入成功后才会登录。", color = Ink)
                        Text("关闭或切到后台后无法再查看。要取消批准，请在电脑上操作。", color = InkDim, fontSize = 13.sp)
                    }
                    QrStep.Rejected -> Text("已拒绝，电脑不能使用本次申请登录。", color = Ink)
                    is QrStep.Failed -> Text(step.problem.hint, color = Ink)
                    QrStep.Closed -> Unit
                }
                TextButton(onClick = flow::close, modifier = Modifier.align(Alignment.CenterHorizontally)) {
                    Text(if (step is QrStep.Working) "关闭（不撤回已提交的操作）" else "关闭")
                }
            }
        }
    }
}

@Composable
private fun QrLoginImport(flow: QrLoginFlow, shown: QrStep.Input) {
    // The system paste action is user-initiated. No clipboard listener or saved credentials.
    var input by remember(shown) { mutableStateOf(QrInput(shown.scanned)) }
    var manual by remember(shown) { mutableStateOf(shown.issue == QrScanIssue.NO_CAMERA) }
    if (manual) {
        if (shown.issue == QrScanIssue.NO_CAMERA) {
            Text("系统相机不可用，可手动输入识别码，或在电脑上使用密码登录。", color = InkDim)
        }
        Text("在电脑上点「无法扫码？显示识别码」，输入完整内容，区分大小写。", color = Ink)
        OutlinedTextField(
            value = input.value,
            onValueChange = { next -> input = QrInput(next, input) },
            modifier = Modifier.fillMaxWidth(),
            label = { Text("电脑识别码") },
            placeholder = { Text("OpenGV:qr-login:v1:…") },
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, autoCorrectEnabled = false),
            isError = input.invalid,
            supportingText = {
                Text(when {
                    input.invalid -> "格式不正确，请核对大小写，勿输入网址、空格或六位确认码。"
                    input.complete -> "格式正确，查看不会批准登录。"
                    else -> "识别码长度 ${input.value.length}/$qrPayloadLength"
                })
            },
            maxLines = 3,
        )
    } else if (input.complete) {
        Pill("已识别 OpenGV 登录码")
        Text("将用上方账号查看这台电脑，不会自动批准。", color = Ink)
    } else {
        val retry = shown.issue == QrScanIssue.UNREADABLE
        if (retry) Text("未能识别。请正对二维码重拍，或手动导入识别码。", color = Bad)
        Text("在自己的电脑上打开「扫码登录」，让完整二维码占满取景框短边。", color = Ink)
        Text("使用系统相机，OpenGV 仅在本机识别，不保存照片。", color = InkDim, fontSize = 13.sp)
        PrimaryAction(if (retry) "重新拍照" else "拍照识别二维码") { flow.capture(shown) }
        TextButton(onClick = { manual = true }, modifier = Modifier.fillMaxWidth()) { Text("输入或粘贴识别码") }
        return
    }
    PrimaryAction("查看待登录电脑", enabled = input.complete) {
        if (input.complete) flow.inspect(shown, input.value)
    }
    TextButton(onClick = { flow.capture(shown) }, modifier = Modifier.fillMaxWidth()) {
        Text(if (manual) "用系统相机拍照识别" else "重新拍照")
    }
}

@Composable
private fun QrLoginDecision(flow: QrLoginFlow, target: QrStep.Target) {
    Column(Modifier.fillMaxWidth().background(SelectedBg, RoundedCornerShape(12.dp)).padding(14.dp)) {
        Text("待登录电脑 · 名称由申请方填写", color = InkDim, fontSize = 13.sp)
        Text(target.name, fontSize = 20.sp, fontWeight = FontWeight.SemiBold, color = Ink)
    }
    QrRemaining(flow, target.until)
    Text("登录后可访问账号和设备目录，可能获得同账号远控权限。设备名可伪造，陌生申请请拒绝。", color = Ink)
    Text("关闭或切到后台后，如需重新查看，请在电脑上刷新二维码。", color = InkDim, fontSize = 13.sp)
    Row(
        Modifier.fillMaxWidth().toggleable(value = target.verified, role = Role.Checkbox,
            onValueChange = { flow.verify(target, it) }),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Checkbox(checked = target.verified, onCheckedChange = null, modifier = Modifier.padding(10.dp))
        Text("我正在这台电脑前，已核对账号和设备名", color = Ink, fontSize = 14.sp)
    }
    PrimaryAction("确认允许登录", enabled = target.verified) { flow.decide(target, approve = true) }
    OutlinedButton(onClick = { flow.decide(target, approve = false) }, modifier = Modifier.fillMaxWidth()) {
        Text("拒绝登录")
    }
}

@Composable
private fun QrRemaining(flow: QrLoginFlow, until: Long) {
    var remaining by remember(until) { mutableStateOf(until - SystemClock.elapsedRealtime()) }
    LaunchedEffect(until) {
        while (remaining > 0) {
            delay(minOf(remaining, 500L))
            remaining = until - SystemClock.elapsedRealtime()
        }
        flow.expire()
    }
    Text("申请剩余 ${(remaining.coerceAtLeast(0) + 999) / 1000} 秒", color = BrandDeep, fontSize = 14.sp)
}
