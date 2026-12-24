# Sell digital downloads

Applies to: Both

Give customers a PDF or ZIP after payment. You can sell a file on its own, add a pattern to a physical kit, or supply different files for different product variants.

## Set up delivery

1. Open the product and go to **Delivery**. Clear **Physical product** for a file-only item. Keep it selected if you also ship an item. For a service without a file, clear both options.
2. Select **Deliver files after payment**. Upload up to 20 PDF or ZIP files per assignment, each up to 32 MiB. Customers see the filenames, so choose short names without confidential information. Check that you have the right to distribute every file and scan it before uploading.
3. Save the product. For a product with new variants, save them first. Under **Files for**, choose a variant to add a bonus file, or select **Replace shared files for this variant** to give that variant its own set.
4. Review **Customer receives**. Leave the two limits blank for unlimited downloads. A time limit starts at payment. File-only items default to one unit per order, including drafts. Allow multiple quantities only if one set of files per order line is appropriate.
5. If customers need to confirm delivery terms, enter the wording in **Required checkout confirmation**. Leave it blank to skip this step.
6. Publish when the files are ready. Check that order email is configured. An unpaid bank transfer stays locked until payment is recorded.

## Test a download

In a password-protected sample store with **Test payment — no charge** enabled, use a sample file and approve the simulated payment. The receipt lets you download the actual file. Verify the file, the download limit and the effect of a refund. Anyone with access to the sample checkout can place a simulated order, so use only files suitable for testing. Removing password protection or selecting a payment provider disables simulated purchases and access to earlier test downloads.

## Help a customer

After payment the receipt lists the files. Customers can also open the order from their confirmation email. A guest who has lost the message can select **Find my downloads** on the sign-in page, enter the checkout email and use the code sent there. This does not create an account.

Open the order and look for **Digital delivery**. Check the status before resending the order email. Resending does not reset limits. Open the **…** menu next to a file to reset its count, extend a deadline by 30 days or permanently revoke access. Open the **…** menu beside **Digital delivery** and choose **Download history** for transfer times, bytes sent and available device and network information. A successful transfer cannot confirm that the customer opened the file.

A cancellation, a full refund or a fully refunded line stops new downloads for the affected purchase. A payment dispute can also suspend downloads. Previously saved copies remain on customer devices.

## Replace a file

On the product, open the **…** menu next to the file, choose **Replace** and save to deliver a new version to future purchases. Select **Also replace this file in past orders** only if earlier buyers should receive the replacement too. Their counts and deadlines carry over. Removing a file from the product leaves existing purchases intact.

The store archive includes private files and transfer records. A database backup alone cannot restore the files. On a self-hosted store, back up `<ASSETS_DIR>.private/downloads` with the database and share the directory between the web server and worker. Keep it outside public web mappings. Allow space for retained versions and restrict order access to staff who need it.
