<?php
defined('WP_UNINSTALL_PLUGIN') || exit;
require_once __DIR__.'/includes/Pairing.php';

// Only the implicit legacy guard belongs to this plugin. The operator owns
// any explicitly configured directory, which may be on another filesystem.
$directory=\Merqa\Migrator\Pairing::legacyDirectory();
if ($directory && !is_link($directory) && is_dir($directory) && (fileperms($directory) & 0077)===0) {
    foreach (new DirectoryIterator($directory) as $entry) {
        if ($entry->isFile() && preg_match('/^[a-f0-9]{64}$/D',$entry->getFilename())) unlink($entry->getPathname());
    }
    rmdir($directory);
}
