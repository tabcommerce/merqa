<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

/**
 * Extra fields CusRev, VillaTheme Photo Reviews and YITH Advanced Reviews keep beside reviews.
 * Keys name the source object. Only signed apply reads can open public CusRev titles.
 * A version only says whether a field changed. It is keyed with the site's own WordPress secret,
 * because a plain digest of a short title or a list of attachment IDs can be confirmed by guessing.
 */
final class ReviewDetails
{
    public const SLOTS = ['title'=>1,'media'=>2,'reply'=>3,'votes'=>4,'criteria'=>5,'external_media'=>6,'qa'=>7,'record'=>8];
    private const PLUGINS = [
        'cusrev' => ['customer-reviews-woocommerce/ivole.php'],
        'villatheme' => ['woo-photo-reviews/woo-photo-reviews.php','woocommerce-photo-reviews/woocommerce-photo-reviews.php'],
        'yith' => ['yith-woocommerce-advanced-reviews/init.php','yith-woocommerce-advanced-reviews-premium/init.php'],
    ];
    // Comment meta key => field. Several keys can feed one field.
    private const META = [
        'cusrev' => ['cr_rev_title'=>'title','ivole_review_image2'=>'media','ivole_review_video2'=>'media','ivole_review_votes'=>'votes',
            'ivole_c_questions'=>'criteria','ivole_review_image'=>'external_media','ivole_review_video'=>'external_media'],
        'villatheme' => ['reviews-images'=>'media'],
    ];
    private const FIXED = ['votes'=>'review_votes','criteria'=>'review_criteria','external_media'=>'review_external_media','qa'=>'review_qa','record'=>'review_file_import'];
    private const YITH_META = ['_ywar_comment_id','_ywar_product_id','_ywar_thumb_ids','_ywar_upvotes_count','_ywar_downvotes_count'];

    /**
     * The key is derived from WordPress's secret keys and never stored or sent. Nothing is created:
     * rotating the site's keys only makes every field look changed in the next preview.
     */
    private static function key(): string
    {
        $material = [];
        foreach (['AUTH_KEY','SECURE_AUTH_KEY','LOGGED_IN_KEY','NONCE_KEY','AUTH_SALT','SECURE_AUTH_SALT','LOGGED_IN_SALT','NONCE_SALT'] as $name) {
            $value = defined($name) ? constant($name) : null;
            // With the sample placeholder in wp-config.php, WordPress keeps the real secret in its options.
            if (!is_string($value) || $value === '' || $value === 'put your unique phrase here') $value = get_site_option(strtolower($name), '');
            if (is_string($value) && $value !== '' && $value !== 'put your unique phrase here') $material[] = $value;
        }
        $material = array_values(array_unique($material));
        if (strlen(implode('', $material)) < 32) throw new \RuntimeException('unreadable_source');
        return hash('sha256', "merqa-migrator review versions v1\0".implode("\0", $material), true);
    }

    private static function rows(string $sql): array
    {
        global $wpdb;
        $rows = $wpdb->get_results($sql, ARRAY_A);
        if ($wpdb->last_error !== '' || !is_array($rows)) throw new \RuntimeException('unreadable_source');
        return $rows;
    }

    private static function quoted(array $values): string
    {
        global $wpdb;
        return implode(',', array_map(static fn($v) => $wpdb->prepare('%s', $v), $values));
    }

    public static function page(string $source, int $after, int $position, ?int $upper, int $first, bool $openTitles): array
    {
        global $wpdb;
        if (!function_exists('get_plugins')) require_once ABSPATH.'wp-admin/includes/plugin.php';
        $installed = (bool)array_intersect(self::PLUGINS[$source], array_keys(get_plugins()));
        if ($source === 'yith') {
            $set = "m.meta_value NOT IN ('','0','a:0:{}')";
            $from = "FROM $wpdb->posts y WHERE y.post_type='ywar_reviews' AND y.post_parent=0 AND (y.post_title<>''
                OR EXISTS (SELECT 1 FROM $wpdb->posts child WHERE child.post_parent=y.ID AND child.post_type='ywar_reviews')
                OR EXISTS (SELECT 1 FROM $wpdb->postmeta m WHERE m.post_id=y.ID AND m.meta_key IN ('_ywar_thumb_ids','_ywar_upvotes_count','_ywar_downvotes_count') AND $set)
                OR NOT EXISTS (SELECT 1 FROM $wpdb->postmeta m WHERE m.post_id=y.ID AND m.meta_key='_ywar_comment_id' AND $set))";
            $id = 'y.ID';
            $kind = "'yith_review'";
        } else {
            $keys = self::quoted(array_keys(self::META[$source]));
            $questions = $source === 'cusrev' ? "c.comment_type='cr_qna' OR " : '';
            $from = "FROM $wpdb->comments c JOIN $wpdb->posts p ON p.ID=c.comment_post_ID WHERE p.post_type='product' AND ($questions(c.comment_type='review'
                AND c.comment_parent=0 AND EXISTS (SELECT 1 FROM $wpdb->commentmeta m WHERE m.comment_id=c.comment_ID AND m.meta_key IN ($keys))))";
            $id = 'c.comment_ID';
            $kind = "CASE WHEN c.comment_type='cr_qna' THEN 'question' ELSE 'review' END";
        }
        $initial = $upper === null;
        if ($initial) $upper = (int)self::rows("SELECT MAX($id) AS hi $from")[0]['hi'];
        $result = ['after'=>$after,'position'=>0,'upper'=>$upper,'items'=>[],'done'=>true,'reason'=>''];
        if (!$installed && !$upper) {
            if (!$initial) throw new \RuntimeException('source_missing');
            return ['reason'=>'source_missing'] + $result;
        }
        // A resumed object is re-read in addition to a full page of later objects, so a short page means exhaustion.
        $objects = self::rows($wpdb->prepare("SELECT $id AS id,$kind AS kind".($source === 'yith' ? ',SUBSTR(y.post_title,1,201) AS title' : '')."
            $from AND $id<=%d AND $id>%d ORDER BY $id LIMIT %d", $upper, $position ? $after-1 : $after, $first+1));
        $fields = $objects ? ($source === 'yith' ? self::yith($objects) : self::native($source, $objects)) : [];
        $secret = $objects ? self::key() : '';
        foreach ($objects as $o) {
            $oid = (int)$o['id'];
            // Every selected object yields an item, so only an exhausted source returns a short page.
            foreach (($fields[$oid] ?? []) ?: ['record'=>['source_removed','']] as $field => $fact) {
                $slot = self::SLOTS[$field];
                if ($oid === $after && $slot <= $position) continue;
                if (count($result['items']) === $first) {
                    if ($oid === $result['after']) $result['position'] = self::SLOTS[end($result['items'])['field']];
                    break 2;
                }
                [$reason, $content] = $fact;
                $item = ['key'=>$o['kind'].':'.$oid,'field'=>$field,'reason'=>$reason];
                if (isset($fact[2])) {
                    $product = $fact[2];
                    $payload = $item['key']."\n".$product."\n".$content;
                    $witness = hash_hmac('sha256', "merqa-migrator cusrev title v1\0".$payload, $secret, true);
                    $item['version'] = hash_hmac('sha256', $payload, $witness);
                    if ($openTitles) $item['review_title'] = ['product_id'=>$product,'text'=>$content,'witness'=>bin2hex($witness)];
                } else {
                    $item['version'] = hash_hmac('sha256', json_encode($item, JSON_THROW_ON_ERROR)."\n".$content, $secret);
                }
                $result['items'][] = $item;
                $result['after'] = $oid;
            }
        }
        $result['done'] = count($result['items']) < $first || ($result['after'] === $upper && !$result['position']);
        return $result;
    }

    /** Object ID => field => [reason, digest input] or [reason, plain title, product], in slot order. */
    private static function native(string $source, array $objects): array
    {
        global $wpdb;
        $map = self::META[$source];
        $ids = implode(',', array_map('intval', array_column($objects, 'id')));
        $counts = $values = $titleProducts = $out = [];
        foreach (self::rows("SELECT m.comment_id AS id,m.meta_key AS k,COUNT(*) AS n FROM $wpdb->commentmeta m
            WHERE m.comment_id IN ($ids) AND m.meta_key IN (".self::quoted(array_keys($map)).') GROUP BY m.comment_id,m.meta_key') as $r) {
            $counts[(int)$r['id']][$r['k']] = (int)$r['n'];
        }
        // Decode values only where the row count already fits the import limits.
        $small = array_keys(array_filter($counts, static fn($c) => ($c['cr_rev_title'] ?? 0) + ($c['ivole_review_image2'] ?? 0) + ($c['ivole_review_video2'] ?? 0) + ($c['reviews-images'] ?? 0) <= 8));
        if ($small) {
            // Read title and visibility together so a concurrent source edit cannot mix them.
            // Exact values, not collation equality: MySQL may treat a space-only password as empty.
            $visibility = $source === 'cusrev' ? ",CASE WHEN HEX(c.comment_approved)=HEX('1') AND HEX(c.comment_type)=HEX('review') AND c.comment_parent=0
                AND HEX(p.post_type)=HEX('product') AND HEX(p.post_status)=HEX('publish') AND LENGTH(p.post_password)=0 THEN p.ID ELSE 0 END AS product" : '';
            $joins = $visibility === '' ? '' : "LEFT JOIN $wpdb->comments c ON c.comment_ID=m.comment_id LEFT JOIN $wpdb->posts p ON p.ID=c.comment_post_ID";
            foreach (self::rows("SELECT m.comment_id AS id,m.meta_key AS k,SUBSTR(m.meta_value,1,2049) AS v $visibility FROM $wpdb->commentmeta m $joins
                WHERE m.comment_id IN (".implode(',', $small).") AND m.meta_key IN ('cr_rev_title','ivole_review_image2','ivole_review_video2','reviews-images')
                ORDER BY m.comment_id,m.meta_id") as $r) {
                $values[(int)$r['id']][$r['k']][] = $r['v'];
                if ($r['k'] === 'cr_rev_title') $titleProducts[(int)$r['id']] = (int)($r['product'] ?? 0);
            }
        }
        foreach ($objects as $o) {
            $oid = (int)$o['id'];
            if ($o['kind'] === 'question') {
                $out[$oid] = ['qa'=>['review_qa','']];
                continue;
            }
            $found = [];
            foreach ($counts[$oid] ?? [] as $key => $n) $found[$map[$key]] = true;
            $v = $values[$oid] ?? null;
            foreach (array_keys(self::SLOTS) as $field) {
                if (empty($found[$field])) continue;
                if (isset(self::FIXED[$field])) $out[$oid][$field] = [self::FIXED[$field], ''];
                elseif ($v === null) $out[$oid][$field] = [$field === 'media' ? 'review_media_limit' : 'unreadable_source', ''];
                elseif ($field === 'title') $out[$oid][$field] = self::cusrevTitle($v['cr_rev_title'] ?? [], $titleProducts[$oid] ?? 0);
                elseif ($source === 'villatheme') $out[$oid][$field] = count($v['reviews-images'] ?? []) === 1 ? self::media_list($v['reviews-images'][0], 6) : ['unreadable_source',''];
                else $out[$oid][$field] = self::media(array_merge($v['ivole_review_image2'] ?? [], $v['ivole_review_video2'] ?? []), 6, count($v['ivole_review_image2'] ?? []), count($v['ivole_review_video2'] ?? []));
            }
        }
        return $out;
    }

    private static function yith(array $objects): array
    {
        global $wpdb;
        $ids = implode(',', array_map('intval', array_column($objects, 'id')));
        $meta = $replies = $native = $out = [];
        foreach (self::rows("SELECT m.post_id AS id,m.meta_key AS k,SUBSTR(m.meta_value,1,2049) AS v FROM $wpdb->postmeta m
            WHERE m.post_id IN ($ids) AND m.meta_key IN (".self::quoted(self::YITH_META).")
            AND NOT EXISTS (SELECT 1 FROM $wpdb->postmeta o WHERE o.post_id=m.post_id AND o.meta_key=m.meta_key AND o.meta_id<m.meta_id)") as $r) {
            $meta[(int)$r['id']][$r['k']] = (string)$r['v'];
        }
        foreach (self::rows("SELECT post_parent AS id,COUNT(*) AS n,MAX(ID) AS last_id,MAX(post_modified_gmt) AS changed FROM $wpdb->posts
            WHERE post_parent IN ($ids) AND post_type='ywar_reviews' GROUP BY post_parent") as $r) $replies[(int)$r['id']] = $r;
        $linked = array_filter(array_map(static fn($m) => ctype_digit($m['_ywar_comment_id'] ?? '') ? (int)$m['_ywar_comment_id'] : 0, $meta));
        if ($linked) {
            foreach (self::rows("SELECT c.comment_ID AS id,c.comment_post_ID AS product FROM $wpdb->comments c JOIN $wpdb->posts p ON p.ID=c.comment_post_ID
                WHERE c.comment_ID IN (".implode(',', $linked).") AND c.comment_type='review' AND c.comment_parent=0 AND p.post_type='product'") as $r) {
                $native[(int)$r['id']] = (string)$r['product'];
            }
        }
        foreach ($objects as $o) {
            $oid = (int)$o['id'];
            $m = $meta[$oid] ?? [];
            $set = static fn($key) => !in_array($m[$key] ?? '', ['','0','a:0:{}'], true);
            // Only a native product review of the recorded product is a destination identity.
            if (!isset($linked[$oid]) || ($native[$linked[$oid]] ?? null) !== ($m['_ywar_product_id'] ?? '')) {
                $out[$oid] = ['record'=>['review_file_import','']];
                continue;
            }
            if ($o['title'] !== '') $out[$oid]['title'] = self::title($o['title']);
            if ($set('_ywar_thumb_ids')) $out[$oid]['media'] = self::media_list($m['_ywar_thumb_ids'], 5);
            if ($r = $replies[$oid] ?? null) $out[$oid]['reply'] = [(int)$r['n'] > 20 ? 'unsupported' : 'target_unverified', $r['n'].':'.$r['last_id'].':'.$r['changed']];
            if ($set('_ywar_upvotes_count') || $set('_ywar_downvotes_count')) $out[$oid]['votes'] = ['review_votes',''];
        }
        return $out;
    }

    private static function title($raw): array
    {
        if (!is_string($raw) || preg_match('//u', $raw) !== 1) return ['unreadable_source',''];
        $title = trim(strip_tags($raw));
        return [$title === '' || preg_match_all('/./us', $title) > 200 ? 'unsupported' : 'target_unverified', hash('sha256', $raw)];
    }

    private static function cusrevTitle(array $values, int $product): array
    {
        if (count($values) !== 1 || !is_string($values[0]) || preg_match('//u', $values[0]) !== 1) return ['unreadable_source',''];
        // The bounded SQL read returns up to 2049 characters. An overlong raw value
        // cannot be mistaken for a complete title after stripping markup and spaces.
        if (strlen($values[0]) > 2048) return ['unsupported',''];
        if ($product <= 0) return ['source_private',hash('sha256',$values[0])];
        $title = preg_replace('/^[\s\p{Z}]+|[\s\p{Z}]+$/u', '', strip_tags($values[0]));
        if ($title === '' || preg_match('/[<>\p{Cc}\p{Zl}\p{Zp}]/u', $title) || preg_match_all('/./us', $title) > 200) return ['unsupported',hash('sha256',$values[0])];
        return ['target_unverified',$title,$product];
    }

    private static function media_list($raw, int $limit): array
    {
        if (!is_string($raw) || !preg_match('/^a:(\d+):/', $raw, $header)) return ['unreadable_source',''];
        if ((int)$header[1] > $limit) return ['review_media_limit',''];
        if (strlen($raw) > 2048) return ['unreadable_source',''];
        $list = @unserialize($raw, ['allowed_classes'=>false,'max_depth'=>2]);
        return is_array($list) && $list ? self::media($list, $limit, 0, 0) : ['unreadable_source',''];
    }

    /** Bounded lists of local attachment IDs only. File type, size and visibility are checked by the eventual private copy. */
    private static function media(array $list, int $limit, int $photos, int $videos): array
    {
        if (count($list) > $limit || $photos > 5 || $videos > 1) return ['review_media_limit',''];
        foreach ($list as $entry) {
            if (is_string($entry) && preg_match('~^https?://~i', $entry)) return ['review_external_media',''];
            if (!(is_int($entry) || is_string($entry)) || !ctype_digit((string)$entry) || (int)$entry < 1) return ['unreadable_source',''];
        }
        return ['target_unverified', hash('sha256', json_encode(array_map('strval', array_values($list)), JSON_THROW_ON_ERROR))];
    }
}
