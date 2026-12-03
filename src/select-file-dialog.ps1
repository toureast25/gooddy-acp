param(
    [Parameter(Mandatory = $true)]
    [string]$Path,
    [int]$TimeoutSeconds = 30
)

$ErrorActionPreference = 'Stop'
$dialogHandle = $null
try {
    Add-Type -AssemblyName UIAutomationClient
    Add-Type -AssemblyName UIAutomationTypes
    Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class GooddyFileDialog {
    [DllImport("user32.dll")]
    public static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
    [DllImport("user32.dll", EntryPoint = "IsWindow")]
    public static extern bool Exists(IntPtr hWnd);
    public static void Close(IntPtr hWnd) { PostMessage(hWnd, 0x0010, IntPtr.Zero, IntPtr.Zero); }
}
'@
    $resolved = (Resolve-Path -LiteralPath $Path).Path
    if (-not (Test-Path -LiteralPath $resolved -PathType Leaf)) {
        throw 'The selected path is not a file.'
    }

    $root = [System.Windows.Automation.AutomationElement]::RootElement
    $windowType = [System.Windows.Automation.ControlType]::Window
    $windowCondition = New-Object System.Windows.Automation.PropertyCondition(
        [System.Windows.Automation.AutomationElement]::ControlTypeProperty,
        $windowType
    )
    $editType = [System.Windows.Automation.ControlType]::Edit
    $editCondition = New-Object System.Windows.Automation.PropertyCondition(
        [System.Windows.Automation.AutomationElement]::ControlTypeProperty,
        $editType
    )
    $buttonType = [System.Windows.Automation.ControlType]::Button
    $buttonCondition = New-Object System.Windows.Automation.PropertyCondition(
        [System.Windows.Automation.AutomationElement]::ControlTypeProperty,
        $buttonType
    )
    $state = [hashtable]::Synchronized(@{ Cancelled = $false; Dialog = $null })
    $watcher = [PowerShell]::Create()
    [void]$watcher.AddScript({
        param($state)
        try {
            while (-not $state.Cancelled) {
                $line = [Console]::In.ReadLine()
                if ($null -eq $line) { break }
                if ($line -eq 'CANCEL') {
                    $state.Cancelled = $true
                    $handle = $state.Dialog
                    if ($null -ne $handle) {
                        [GooddyFileDialog]::Close([IntPtr]$handle)
                    }
                    break
                }
            }
        } catch {}
    }).AddArgument($state)
    [void]$watcher.BeginInvoke()

    $existing = @{}
    foreach ($window in $root.FindAll([System.Windows.Automation.TreeScope]::Children, $windowCondition)) {
        $existing[[int]$window.Current.NativeWindowHandle] = $true
    }
    [Console]::Out.WriteLine('READY')
    [Console]::Out.Flush()

    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
    $dialog = $null
    while ([DateTime]::UtcNow -lt $deadline) {
        if ($state.Cancelled) { throw 'File dialog selection was cancelled.' }
        $candidates = @()
        foreach ($window in $root.FindAll([System.Windows.Automation.TreeScope]::Children, $windowCondition)) {
            $handle = [int]$window.Current.NativeWindowHandle
            if ($window.Current.ClassName -eq '#32770' -and -not $existing.ContainsKey($handle)) {
                $candidates += $window
            }
        }
        if ($candidates.Count -gt 1) {
            throw 'More than one new file dialog appeared; refusing to choose one.'
        }
        if ($candidates.Count -eq 1) {
            $dialog = $candidates[0]
            $dialogHandle = [IntPtr][int]$dialog.Current.NativeWindowHandle
            $state.Dialog = [int]$dialogHandle
            if ($state.Cancelled) {
                [GooddyFileDialog]::Close($dialogHandle)
                throw 'File dialog selection was cancelled.'
            }
            break
        }
        Start-Sleep -Milliseconds 100
    }
    if ($null -eq $dialog) {
        throw 'No new Windows file dialog appeared.'
    }

    $edit = $null
    foreach ($item in $dialog.FindAll([System.Windows.Automation.TreeScope]::Descendants, $editCondition)) {
        if ($item.Current.AutomationId -eq '1148' -or $item.Current.Name -eq 'File name') {
            $edit = $item
            break
        }
    }
    if ($null -eq $edit) {
        throw 'The file dialog has no accessible filename field.'
    }
    $valuePattern = $edit.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
    $valuePattern.SetValue($resolved)

    $open = $null
    foreach ($item in $dialog.FindAll([System.Windows.Automation.TreeScope]::Descendants, $buttonCondition)) {
        if ($item.Current.IsEnabled -and ($item.Current.AutomationId -eq '1' -or $item.Current.Name -eq 'Open')) {
            $open = $item
            break
        }
    }
    if ($null -eq $open) {
        throw 'The file dialog has no accessible Open button.'
    }
    $invokePattern = $open.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
    $invokePattern.Invoke()

    [Console]::Out.WriteLine([string]$dialogHandle.ToInt64())
    [Console]::Out.Flush()
    $closeDeadline = [DateTime]::UtcNow.AddSeconds([Math]::Max(5, $TimeoutSeconds))
    while ([GooddyFileDialog]::Exists($dialogHandle) -and [DateTime]::UtcNow -lt $closeDeadline) {
        if ($state.Cancelled) { throw 'File dialog selection was cancelled.' }
        Start-Sleep -Milliseconds 100
    }
    if ([GooddyFileDialog]::Exists($dialogHandle)) {
        throw 'The file dialog did not close after Open.'
    }
    $state.Dialog = $null
    if ($state.Cancelled) { throw 'File dialog selection was cancelled.' }
    [Console]::Out.WriteLine((@{ ok = $true } | ConvertTo-Json -Compress))
    exit 0
} catch {
    if ($null -ne $dialogHandle) {
        [void][GooddyFileDialog]::Close($dialogHandle)
        $cleanupDeadline = [DateTime]::UtcNow.AddSeconds(2)
        while ([GooddyFileDialog]::Exists($dialogHandle) -and [DateTime]::UtcNow -lt $cleanupDeadline) {
            Start-Sleep -Milliseconds 100
        }
    }
    $message = $_.Exception.Message -replace '[\r\n]+', ' '
    [Console]::Out.WriteLine((@{ ok = $false; error = $message } | ConvertTo-Json -Compress))
    exit 1
}
