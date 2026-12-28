package de.finalcloud.app.data

import androidx.room.AutoMigration
import androidx.room.TypeConverters
import androidx.room.Database
import androidx.room.RoomDatabase

@TypeConverters(MailConverters::class)
@Database(entities = [Account::class, MailEntity::class, MailBody::class, Extraction::class], version = 4,
    autoMigrations = [AutoMigration(from = 2, to = 3), AutoMigration(from = 3, to = 4)], exportSchema = true)
abstract class FinalCloudDatabase : RoomDatabase() {
    abstract fun mail(): MailDao
}
